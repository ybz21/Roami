package app

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// SessionClient runs Roami commands in the current process.
type SessionClient struct{}

func (c SessionClient) Run(args ...string) (string, error) {
	return c.RunCtx(context.Background(), args...)
}

func (SessionClient) RunCtx(ctx context.Context, args ...string) (string, error) {
	application := New().WithContext(ctx)
	service := application.Sessions()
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
				row, err := service.Resolve(args[1])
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
