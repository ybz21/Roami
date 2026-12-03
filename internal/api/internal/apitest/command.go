package apitest

import (
	"bytes"
	"context"
	"os/exec"
)

type Command struct {
	Bin    string
	Prefix []string
}

func (c Command) command(ctx context.Context, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, c.Bin, append(append([]string(nil), c.Prefix...), args...)...)
}

func (c Command) Run(args ...string) (string, error) {
	return c.RunCtx(context.Background(), args...)
}

func (c Command) RunCtx(ctx context.Context, args ...string) (string, error) {
	out, err := c.command(ctx, args).CombinedOutput()
	return string(out), err
}

func (c Command) RunJSON(args ...string) (string, string, error) {
	cmd := c.command(context.Background(), args)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return out.String(), errOut.String(), err
}
