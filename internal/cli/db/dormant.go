package db

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

type DormantReceiptOwner interface {
	LockReceiptPublication() (func(), error)
	OwnedSessionIDs() (map[string]bool, error)
}

func PruneDormant(rt runtime.Runtime, args []string, owner DormantReceiptOwner, w io.Writer) error {
	const usage = "用法：roami db prune dormant --before YYYY-MM-DD [--apply TOKEN] [--json]"
	if len(args) == 0 || args[0] != "dormant" {
		return fmt.Errorf("%s", usage)
	}
	flags := flag.NewFlagSet("prune dormant", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	before := flags.String("before", "", "")
	apply := flags.String("apply", "", "")
	asJSON := flags.Bool("json", false, "")
	if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
		return fmt.Errorf("%s", usage)
	}
	cutoff, err := time.Parse(time.DateOnly, *before)
	if err != nil || cutoff.After(rt.Now()) {
		return fmt.Errorf("--before 需要一个不晚于今天的 UTC 日期（YYYY-MM-DD）")
	}
	var applyRequested bool
	flags.Visit(func(f *flag.Flag) { applyRequested = applyRequested || f.Name == "apply" })
	if applyRequested {
		if raw, err := hex.DecodeString(*apply); err != nil || len(raw) != 32 {
			return fmt.Errorf("--apply 需要使用预览中的确认码")
		}
	}
	if applyRequested {
		release, err := owner.LockReceiptPublication()
		if err != nil {
			return fmt.Errorf("无法取得执行回执维护锁: %w", err)
		}
		defer release()
	}
	host := sessionipc.NewManager(rt.DataDir, "", "")
	defer host.Close()
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	plan, err := meta.PruneDormant(cutoff, *apply, func() (sessmeta.DormantObservations, error) {
		managed, err := owner.OwnedSessionIDs()
		if err != nil {
			return sessmeta.DormantObservations{}, fmt.Errorf("无法核对受管会话归属: %w", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		observed := sessmeta.DormantObservations{Managed: managed}
		router, err := host.ExistingRouter(ctx)
		if errors.Is(err, sessionipc.ErrNoActiveHost) {
			return observed, nil
		}
		if err != nil {
			return observed, err
		}
		rows, err := router.ListByKind(ctx, sessionbackend.BackendNative)
		if err != nil {
			return observed, err
		}
		observed.Live = make(map[string]bool, len(rows))
		for _, row := range rows {
			observed.Live[row.ID] = row.Status != sessionbackend.StatusExited
		}
		return observed, nil
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(w).Encode(plan)
	}

	fmt.Fprintf(w, "数据库 %s\n截止日期 %s UTC（不含当日）\n", plan.Database, *before)
	total := 0
	for _, batch := range plan.Batches {
		fmt.Fprintf(w, "  %-6s epoch=%q boot=%q", batch.Backend, batch.Epoch, batch.BootID)
		reasons := make([]string, 0, len(batch.Counts))
		for reason, count := range batch.Counts {
			reasons = append(reasons, reason)
			total += count
		}
		sort.Strings(reasons)
		for _, reason := range reasons {
			fmt.Fprintf(w, " %s=%d", reason, batch.Counts[reason])
		}
		fmt.Fprintln(w)
	}
	if applyRequested {
		fmt.Fprintf(w, "已删除 %d 条台账记录\n", plan.Removed)
		if plan.Backup != "" {
			fmt.Fprintf(w, "备份 %s\n", plan.Backup)
		}
		return nil
	}
	fmt.Fprintf(w, "休眠 %d 条，候选 %d 条\n", total, len(plan.Candidates))
	for _, candidate := range plan.Candidates {
		fmt.Fprintf(w, "  %s %s %q\n", candidate.ID, candidate.DiedAt, candidate.Dir)
	}
	if len(plan.Candidates) != 0 {
		fmt.Fprintf(w, "确认后执行 roami db prune dormant --before %s --apply %s\n", *before, plan.Token)
	}
	return nil
}
