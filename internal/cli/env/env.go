package env

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/terminal/ui"
)

type entry struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

func Run(rt runtime.Runtime, args []string, w io.Writer) error {
	if err := rt.EnsureDirs(); err != nil {
		return err
	}
	subcmd := "list"
	if len(args) > 0 {
		subcmd = args[0]
		args = args[1:]
	}
	switch subcmd {
	case "ls", "list":
		if len(args) > 0 && args[0] == "--json" {
			return ListJSON(rt, w)
		}
		return ListText(rt, w)
	case "--json":
		return ListJSON(rt, w)
	case "set":
		if len(args) < 1 {
			return fmt.Errorf("usage: roami session env set KEY=VALUE")
		}
		return Set(rt, args[0], w)
	case "rm", "del", "delete":
		if len(args) < 1 {
			return fmt.Errorf("usage: roami session env rm KEY")
		}
		return Remove(rt, args[0], w)
	case "clear":
		return Clear(rt, w)
	case "push":
		if slices.Contains(args, "--json") {
			return PushJSON(rt, w, slices.Contains(args, "--preview"))
		}
		return Push(rt, w)
	default:
		if strings.Contains(subcmd, "=") {
			return Set(rt, subcmd, w)
		}
		return fmt.Errorf("unknown subcommand: env %s", subcmd)
	}
}

func ListJSON(rt runtime.Runtime, w io.Writer) error {
	entries := []entry{}
	for _, line := range readEnvLines(rt) {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			entries = append(entries, entry{Key: k, Value: v})
		}
	}
	return json.NewEncoder(w).Encode(entries)
}

// ListText prints the global env vars.
func ListText(rt runtime.Runtime, w io.Writer) error {
	lines := readEnvLines(rt)
	if len(lines) == 0 {
		ui.Info(w, "无全局环境变量")
		return nil
	}
	p := ui.P()
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  %s %s\n\n", ui.Bold("全局环境变量"), ui.Dim("("+rt.EnvFile+")"))
	for _, line := range lines {
		k, v, _ := strings.Cut(line, "=")
		fmt.Fprintf(w, "    %s%s%s=%s%s%s\n", p.Green, k, p.Reset, p.Dim, v, p.Reset)
	}
	fmt.Fprintln(w)
	return nil
}

func Set(rt runtime.Runtime, kv string, w io.Writer) error {
	if !strings.Contains(kv, "=") {
		return fmt.Errorf("usage: roami session env set KEY=VALUE")
	}
	key, _, _ := strings.Cut(kv, "=")
	lines := readEnvLines(rt)
	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		k, _, ok := strings.Cut(line, "=")
		if ok && k == key {
			continue
		}
		out = append(out, line)
	}
	out = append(out, kv)
	if err := os.WriteFile(rt.EnvFile, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "设置 %s\n", kv)
	return err
}

func Remove(rt runtime.Runtime, key string, w io.Writer) error {
	if _, err := os.Stat(rt.EnvFile); err != nil {
		_, err := fmt.Fprintln(w, "无环境变量配置")
		return err
	}
	lines := readEnvLines(rt)
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		k, _, ok := strings.Cut(line, "=")
		if ok && k == key {
			continue
		}
		out = append(out, line)
	}
	if err := os.WriteFile(rt.EnvFile, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "已删除 %s\n", key)
	return err
}

func Clear(rt runtime.Runtime, w io.Writer) error {
	if err := os.RemoveAll(rt.EnvFile); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w, "全局环境变量已清空")
	return err
}

func liveNativeBackend(ctx context.Context, rt runtime.Runtime) (sessionbackend.SessionBackend, func()) {
	mgr := sessionipc.NewManager(rt.DataDir, "", "")
	router, err := mgr.ExistingRouter(ctx)
	if err != nil {
		mgr.Close()
		return nil, func() {}
	}
	return router, mgr.Close
}

func liveNativeSessionIDs(ctx context.Context, backend sessionbackend.SessionBackend) []string {
	if backend == nil {
		return nil
	}
	rows, err := backend.List(ctx)
	if err != nil {
		return nil
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Status == sessionbackend.StatusAlive {
			ids = append(ids, row.ID)
		}
	}
	return ids
}

func injectNativeEnv(ctx context.Context, backend sessionbackend.SessionBackend, sess string, pairs []string) error {
	if backend == nil || len(pairs) == 0 {
		return nil
	}
	var cmds []string
	for _, line := range pairs {
		if _, _, ok := strings.Cut(line, "="); ok {
			cmds = append(cmds, "export "+line)
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	cmds = append(cmds, "clear")
	_, err := backend.Submit(ctx, sessionbackend.Target{SessionID: sess}, sessionbackend.SubmitReq{
		RequestID:      uuid.NewString(),
		Payload:        strings.Join(cmds, "; "),
		SubmitEnter:    true,
		BracketedPaste: true,
	})
	return err
}

// Push injects the env file into every live native session.
func Push(rt runtime.Runtime, w io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend, closeHost := liveNativeBackend(ctx, rt)
	defer closeHost()
	return PushWithBackend(ctx, rt, backend, w)
}

func PushWithBackend(ctx context.Context, rt runtime.Runtime, backend sessionbackend.SessionBackend, w io.Writer) error {
	sessions := liveNativeSessionIDs(ctx, backend)
	if len(sessions) == 0 {
		ui.Info(w, "没有活跃会话")
		return nil
	}
	pairs := rt.EnvPairs()
	if len(pairs) == 0 {
		ui.Info(w, "无环境变量可推送")
		return nil
	}
	for _, sess := range sessions {
		if err := injectNativeEnv(ctx, backend, sess, pairs); err != nil {
			return fmt.Errorf("environment push failed for %s", sess)
		}
		ui.Ok(w, "已推送到 %s", ui.Bold(sess))
	}
	return nil
}

type pushResult struct {
	Sessions []string `json:"sessions"`
	Keys     []string `json:"keys"`
	Success  int      `json:"success"`
	Failed   int      `json:"failed"`
	Skipped  int      `json:"skipped"`
}

// Preview and receipts contain names and counts, never environment values.
func PushJSON(rt runtime.Runtime, w io.Writer, preview bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend, closeHost := liveNativeBackend(ctx, rt)
	defer closeHost()
	return PushJSONWithBackend(ctx, rt, backend, w, preview)
}

func PushJSONWithBackend(ctx context.Context, rt runtime.Runtime, backend sessionbackend.SessionBackend, w io.Writer, preview bool) error {
	sessions := liveNativeSessionIDs(ctx, backend)
	if sessions == nil {
		sessions = []string{}
	}
	result := pushResult{Sessions: sessions, Keys: []string{}}
	pairs := rt.EnvPairs()
	for _, pair := range pairs {
		if key, _, ok := strings.Cut(pair, "="); ok {
			result.Keys = append(result.Keys, key)
		}
	}
	slices.Sort(result.Keys)
	result.Keys = slices.Compact(result.Keys)
	if !preview {
		for _, sess := range result.Sessions {
			if len(result.Keys) == 0 {
				result.Skipped++
			} else if injectNativeEnv(ctx, backend, sess, pairs) != nil {
				result.Failed++
			} else {
				result.Success++
			}
		}
	}
	return json.NewEncoder(w).Encode(result)
}

func readEnvLines(rt runtime.Runtime) []string {
	b, err := os.ReadFile(rt.EnvFile)
	if err != nil {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}
