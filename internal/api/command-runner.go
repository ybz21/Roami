package api

import (
	"context"
	"regexp"
)

type commandRunner interface {
	Run(args ...string) (string, error)
	RunCtx(ctx context.Context, args ...string) (string, error)
	RunJSON(args ...string) (stdout, stderr string, err error)
}

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripANSI(s string) string { return ansiRE.ReplaceAllString(s, "") }
