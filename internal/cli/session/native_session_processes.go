package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"time"

	roamirt "github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func nativeCLIProcesses(cli sessionbackend.SessionBackend, args []string, stop bool, out, errOut io.Writer) (bool, int) {
	if len(args) == 0 {
		if stop {
			fmt.Fprintln(errOut, "usage: roami session process-stop <session> <pid> <start> [--force]")
		} else {
			fmt.Fprintln(errOut, "usage: roami session processes <session>")
		}
		return true, 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, err := resolveNativeSessionID(ctx, cli, args[0])
	if errors.Is(err, sessionbackend.ErrSessionNotFound) {
		fmt.Fprintf(errOut, "session not found: %s\n", args[0])
		return true, 1
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	state, err := cli.Observe(ctx, id)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	if !stop {
		data, err := session.InspectNativeProcesses(ctx, state)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return true, 1
		}
		_ = json.NewEncoder(out).Encode(data)
		return true, 0
	}
	if len(args) < 3 {
		fmt.Fprintln(errOut, "usage: roami session process-stop <session> <pid> <start> [--force]")
		return true, 2
	}
	pid, err := strconv.Atoi(args[1])
	if err != nil {
		fmt.Fprintln(errOut, "SESSION_PROCESS_STALE")
		return true, 2
	}
	force := false
	for _, arg := range args[3:] {
		switch arg {
		case "--force":
			force = true
		case "--json":
		default:
			fmt.Fprintln(errOut, "invalid process-stop argument")
			return true, 2
		}
	}
	rt := roamirt.New()
	rt.Context = ctx
	release, err := rt.InputLease("=" + id)
	if err == nil {
		defer release()
		err = session.StopNativeProcess(state, pid, args[2], force)
	}
	if err != nil {
		fmt.Fprintln(errOut, err)
		return true, 1
	}
	_ = json.NewEncoder(out).Encode(map[string]bool{"signalled": true})
	return true, 0
}
