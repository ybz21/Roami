package api

import (
	"bytes"
	"context"
	"os/exec"
)

type commandFixture struct {
	bin    string
	prefix []string
}

func (c commandFixture) command(ctx context.Context, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, c.bin, append(append([]string(nil), c.prefix...), args...)...)
}

func (c commandFixture) Run(args ...string) (string, error) {
	return c.RunCtx(context.Background(), args...)
}

func (c commandFixture) RunCtx(ctx context.Context, args ...string) (string, error) {
	out, err := c.command(ctx, args).CombinedOutput()
	return string(out), err
}

func (c commandFixture) RunJSON(args ...string) (string, string, error) {
	cmd := c.command(context.Background(), args)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	return out.String(), errOut.String(), err
}
