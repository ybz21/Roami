package session

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
)

func nativeCLIHost(mgr *sessionipc.Manager, args []string, out, errOut io.Writer) (bool, int) {
	if len(args) == 0 {
		fmt.Fprintln(errOut, "usage: roami session host <status|upgrade> [--json]")
		return true, 2
	}
	sub := args[0]
	jsonOut := false
	for _, a := range args[1:] {
		switch a {
		case "--json":
			jsonOut = true
		default:
			fmt.Fprintf(errOut, "unknown flag for session host %s: %s\n", sub, a)
			return true, 2
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	switch sub {
	case "status":
		report, err := mgr.HostStatus(ctx)
		if err != nil {
			fmt.Fprintf(errOut, "host status failed: %v\n", err)
			return true, 1
		}
		if jsonOut {
			_ = json.NewEncoder(out).Encode(report)
			return true, 0
		}
		if report.CurrentHost == "" && len(report.Hosts) == 0 {
			fmt.Fprintln(out, "no active roami-term host")
			return true, 0
		}
		fmt.Fprintf(out, "current=%s generation=%d\n", report.CurrentHost, report.Generation)
		for _, h := range report.Hosts {
			mark := " "
			if h.Current {
				mark = "*"
			}
			reach := "unreachable"
			if h.Reachable {
				reach = fmt.Sprintf("panes=%d", h.ActivePanes)
			}
			fmt.Fprintf(out, "%s %s state=%s pid=%d %s\n", mark, h.HostID, h.State, h.PID, reach)
		}
		return true, 0

	case "upgrade":
		res, err := mgr.UpgradeHost(ctx)
		if err != nil {
			fmt.Fprintf(errOut, "host upgrade failed: %v\n", err)
			return true, 1
		}
		if jsonOut {
			_ = json.NewEncoder(out).Encode(res)
			return true, 0
		}
		prev := strings.TrimSpace(res.PreviousHost)
		if prev == "" {
			fmt.Fprintf(out, "started roami-term host %s (pid=%d generation=%d)\n", res.CurrentHost, res.PID, res.Generation)
		} else {
			fmt.Fprintf(out, "upgraded roami-term host %s -> %s (pid=%d generation=%d); existing sessions remain on %s until closed\n",
				prev, res.CurrentHost, res.PID, res.Generation, prev)
		}
		return true, 0

	default:
		fmt.Fprintf(errOut, "unknown session host subcommand %q (use status or upgrade)\n", sub)
		return true, 2
	}
}
