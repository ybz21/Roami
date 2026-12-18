package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/session"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/backend/agentapi"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

func reconcileRetiredNativeHosts(mgr *sessionipc.Manager, meta *sessmeta.Store, liveHosts map[string]bool) {
	if mgr == nil || meta == nil {
		return
	}
	hostIDs, err := meta.LiveHostIDs(string(sessionbackend.BackendNative))
	if err != nil || len(hostIDs) == 0 {
		return
	}
	if len(liveHosts) > 0 {
		candidates := make([]string, 0, len(hostIDs))
		for _, id := range hostIDs {
			if !liveHosts[id] {
				candidates = append(candidates, id)
			}
		}
		hostIDs = candidates
	}
	if len(hostIDs) == 0 {
		return
	}
	retired := mgr.ReconcileRetiredHosts(hostIDs)
	if len(retired) == 0 {
		return
	}
	bootID := ""
	if raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id"); err == nil {
		bootID = strings.TrimSpace(string(raw))
	}
	for _, hostID := range retired {
		meta.ReconcileHostGone(string(sessionbackend.BackendNative), hostID, bootID)
	}
}

func nativeCLIList(mgr *sessionipc.Manager, cli *sessionbackend.Router, paths storage.Paths, args []string, hostRows bool, out, errOut io.Writer) int {
	var asJSON, tree, liveOnly bool
	for _, arg := range args {
		switch strings.ToLower(arg) {
		case "--json":
			asJSON = true
		case "--tree":
			tree = true
		case "--live":
			liveOnly = true
		}
	}
	if liveOnly && (!asJSON || tree) {
		fmt.Fprintln(errOut, "--live requires --json and cannot be combined with --tree")
		return 2
	}

	list := []sessionbackend.SessionSummary{}
	if cli != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var (
			rows []sessionbackend.SessionSummary
			err  error
		)
		if hostRows {
			rows, err = cli.ListByKind(ctx, sessionbackend.BackendNative)
		} else {
			rows, err = cli.List(ctx)
		}
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		for _, row := range rows {
			if liveOnly && row.Status == sessionbackend.StatusUnknown {
				fmt.Fprintln(errOut, "SESSION_OBSERVATION_FAILED")
				return 1
			}
			if !liveOnly || row.Status == sessionbackend.StatusAlive {
				list = append(list, row)
			}
		}
	}

	var err error
	if hostRows && asJSON && !tree {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		err = enc.Encode(list)
	} else {
		meta := sessmeta.New(paths.Home)
		meta.DataDir = paths.Data
		liveHosts := make(map[string]bool)
		liveByHost := make(map[string][]string)
		for _, row := range list {
			if row.Backend == sessionbackend.BackendNative && row.HostInstanceID != "" && row.Status == sessionbackend.StatusAlive {
				liveHosts[row.HostInstanceID] = true
				liveByHost[row.HostInstanceID] = append(liveByHost[row.HostInstanceID], row.ID)
			}
		}
		for hostID, ids := range liveByHost {
			meta.ReconcileHostRestartAlive(string(sessionbackend.BackendNative), hostID, ids)
		}
		reconcileRetiredNativeHosts(mgr, meta, liveHosts)
		items := session.NativeRoster(list, meta, liveOnly, hostRows)
		if tree {
			err = session.WriteSessionTree(items, asJSON, out)
		} else {
			err = session.WriteSessionList(items, asJSON, out)
		}
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}

func nativeCLIResolve(cli nativeTerminalBackend, args []string, out, errOut io.Writer) (bool, int) {
	var token string
	strict, asJSON := false, false
	for _, a := range args {
		switch a {
		case "--strict":
			strict = true
		case "--json":
			asJSON = true
		default:
			if !strings.HasPrefix(a, "-") && token == "" {
				token = a
			}
		}
	}
	if token == "" {
		fmt.Fprintln(errOut, "usage: roami session resolve <session> [--strict] [--json]")
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := cli.List(ctx)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	var exact *sessionbackend.SessionSummary
	var labelMatches []sessionbackend.SessionSummary
	for i := range list {
		if list[i].ID == token {
			exact = &list[i]
			break
		}
		if list[i].Label == token {
			labelMatches = append(labelMatches, list[i])
		}
	}
	var hit *sessionbackend.SessionSummary
	if exact != nil {
		hit = exact
	} else if len(labelMatches) == 1 {
		hit = &labelMatches[0]
	} else if len(labelMatches) > 1 {
		if strict {
			ids := make([]string, len(labelMatches))
			for i, m := range labelMatches {
				ids[i] = m.ID
			}
			fmt.Fprintf(errOut, "ambiguous session %q: %s\n", token, strings.Join(ids, ", "))
			return true, 1
		}
		hit = &labelMatches[0]
	}
	if hit == nil {
		fmt.Fprintf(errOut, "session not found: %s\n", token)
		return true, 1
	}
	if asJSON {
		label := hit.Label
		if label == "" {
			label = hit.ID
		}
		identity := "native:" + hit.HostInstanceID + ":" + hit.ID
		if hit.Backend == sessionbackend.BackendAgentAPI && hit.AgentSessionUUID != "" {
			identity = agentapi.Identity(hit.AgentSessionUUID)
		}
		payload := map[string]any{
			"id":       hit.ID,
			"session":  hit.ID,
			"label":    label,
			"backend":  string(hit.Backend),
			"identity": identity,
		}
		if hit.HostInstanceID != "" {
			payload["hostInstanceId"] = hit.HostInstanceID
		}
		_ = json.NewEncoder(out).Encode(payload)
		return true, 0
	}
	fmt.Fprintln(out, hit.ID)
	return true, 0
}
