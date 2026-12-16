package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
)

// SessionClient runs Roami commands in the current process.
type SessionClient struct{}

func (c SessionClient) Run(args ...string) (string, error) {
	return c.RunCtx(context.Background(), args...)
}

func (SessionClient) RunCtx(ctx context.Context, args ...string) (string, error) {
	application := New().WithContext(ctx)
	mgr := sessionipc.NewManager(application.rt.DataDir, "", "")
	defer mgr.Close()
	router, _ := mgr.ExistingRouter(ctx)
	var backend sessionbackend.SessionBackend
	if router != nil {
		backend = router
	}
	service := application.SessionsWithBackend(backend)
	if len(args) > 0 {
		switch args[0] {
		case "ls":
			if len(args) == 2 && args[1] == "--json" {
				rows, err := service.List(ctx)
				if err != nil {
					return "", err
				}
				b, err := json.Marshal(rows)
				return string(b), err
			}
		case "send":
			if len(args) >= 3 {
				return "", service.Send(ctx, args[1], strings.Join(args[2:], " "))
			}
		case "rename":
			if len(args) >= 3 {
				return "", service.Rename(ctx, args[1], strings.Join(args[2:], " "))
			}
		case "kill":
			if len(args) >= 2 {
				return "", service.Kill(ctx, args[1], slices.Contains(args[2:], "--cascade"))
			}
		case "resolve":
			if len(args) >= 2 {
				row, err := service.Resolve(ctx, args[1])
				if err != nil {
					return "", err
				}
				if slices.Contains(args[2:], "--json") {
					b, err := json.Marshal(row)
					return string(b), err
				}
				return row["name"], nil
			}
		case "capture":
			if len(args) >= 2 {
				lines := "200"
				if len(args) >= 4 && (args[2] == "--lines" || args[2] == "-n") {
					lines = args[3]
				}
				return service.Capture(ctx, args[1], lines)
			}
		case "pause", "resume":
			if len(args) >= 2 {
				if backend == nil {
					return "", fmt.Errorf("SESSION_TARGET_NOT_FOUND")
				}
				state, err := backend.Observe(ctx, args[1])
				if errors.Is(err, sessionbackend.ErrSessionNotFound) {
					return "", fmt.Errorf("SESSION_TARGET_NOT_FOUND")
				}
				if err != nil {
					return "", err
				}
				pause := args[0] == "pause"
				if err := application.rt.SetPausedNative(ctx, state, pause, "manual"); err != nil {
					return "", err
				}
				b, err := json.Marshal(map[string]bool{"paused": pause})
				return string(b), err
			}
		case "reclaim":
			if len(args) >= 2 {
				if backend == nil {
					return "", fmt.Errorf("native terminal host unavailable")
				}
				state, err := backend.Observe(ctx, args[1])
				if err != nil {
					return "", err
				}
				relief, err := application.rt.ReclaimNativeSession(state, false)
				if err != nil {
					return "", err
				}
				b, err := json.Marshal(relief)
				return string(b), err
			}
		case "compact":
			if len(args) >= 2 {
				if backend == nil {
					return "", fmt.Errorf("native terminal host unavailable")
				}
				state, err := backend.Observe(ctx, args[1])
				if err != nil {
					return "", err
				}
				relief, err := application.rt.CompactNativeSession(ctx, backend, state, false)
				if err != nil {
					return "", err
				}
				b, err := json.Marshal(relief)
				return string(b), err
			}
		}
	}
	var out bytes.Buffer
	err := application.WithOutput(&out).Run(args)
	return out.String(), err
}

func (c SessionClient) RunJSON(args ...string) (stdout, stderr string, err error) {
	out, err := c.Run(args...)
	if err != nil {
		return out, err.Error(), err
	}
	return out, "", nil
}
