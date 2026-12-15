package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/procctl"
	"github.com/ybz21/Roami/internal/session/lifecycle"
)

type RemoteFailure struct {
	Phase  string `json:"phase"`
	Kind   string `json:"kind"`
	Remote string `json:"remote"`
	Branch string `json:"branch,omitempty"`
}

func remoteFailure(remote, branch, phase, kind, detail string) *Err {
	target := branch
	if target == "" {
		target = "HEAD"
	}
	e := errf("FETCH_FAILED", "%s %s/%s: %s", phase, remote, target, detail)
	e.Extra = map[string]any{"remoteFailure": RemoteFailure{Phase: phase, Kind: kind, Remote: remote, Branch: branch}}
	return e
}

func gitRemote(ctx context.Context, dir, remote, branch string, attempts int, timeout time.Duration, args ...string) (string, error) {
	var failures []string
	kind := "unknown"
	for i := 1; i <= attempts; i++ {
		attempt := fmt.Sprintf("worktree git %s operation=%q repo=%q remote=%q branch=%q attempt=%d",
			args[0], sessionlifecycle.OperationID(ctx), dir, remote, branch, i)
		log.Printf("%s result=running timeout=%s", attempt, timeout)
		started := time.Now()
		out, stderr, err := runGitRemote(ctx, dir, timeout, args...)
		elapsed := time.Since(started).Round(time.Millisecond)
		if err == nil {
			log.Printf("%s result=ok duration=%s", attempt, elapsed)
			return out, nil
		}
		detail := gitRemoteDetail(stderr, err)
		kind = gitRemoteKind(stderr, err)
		retry := i < attempts && ctx.Err() == nil && transientGitRemoteError(stderr, err)
		log.Printf("%s duration=%s retry=%t kind=%s", attempt, elapsed, retry, kind)
		failures = append(failures, fmt.Sprintf("attempt %d (%s): %s", i, elapsed, detail))
		if !retry {
			break
		}
	}
	return "", remoteFailure(remote, branch, args[0], kind, strings.Join(failures, "\n"))
}

func runGitRemote(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := gitCommand(ctx, dir, args...)
	cmd.Env = withDefaultEnv(cmd.Env,
		"GIT_HTTP_LOW_SPEED_LIMIT", "1000",
		"GIT_HTTP_LOW_SPEED_TIME", "20",
		"SSH_ASKPASS_REQUIRE", "never",
	)
	// Git transports and index-pack can outlive git and keep its output pipes open.
	procctl.SetProcessGroup(cmd)
	cmd.Cancel = func() error {
		procctl.SignalGroup(cmd.Process.Pid, true)
		return nil
	}
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return string(out), stderr.String(), err
}

func withDefaultEnv(env []string, pairs ...string) []string {
	for i := 0; i+1 < len(pairs); i += 2 {
		key, val := pairs[i], pairs[i+1]
		prefix := key + "="
		found := false
		for _, entry := range env {
			if strings.HasPrefix(entry, prefix) {
				found = true
				break
			}
		}
		if !found {
			env = append(env, prefix+val)
		}
	}
	return env
}

var gitRemoteURL = regexp.MustCompile(`[[:alpha:]][[:alnum:].+-]*://[^[:space:]'"<>]+`)

func gitRemoteDetail(stderr string, err error) string {
	detail := strings.TrimSpace(gitRemoteURL.ReplaceAllString(strings.ReplaceAll(stderr, "\r", "\n"), "<remote URL>"))
	if detail == "" {
		return err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err.Error() + "\n" + detail
	}
	return detail
}

func gitRemoteKind(stderr string, err error) string {
	message := strings.ToLower(gitRemoteURL.ReplaceAllString(stderr, "<remote URL>"))
	for _, kind := range []struct {
		name    string
		signals []string
	}{
		{"proxy", []string{"could not resolve proxy", "connect to proxy", "proxy connect", "proxy authentication", "proxy error", "returned error: 407"}},
		{"dns", []string{"could not resolve host", "could not resolve hostname", "name resolution", "name or service not known", "no such host"}},
		{"tls", []string{"tls", "ssl", "certificate", "gnutls_handshake"}},
		{"auth", []string{"authentication failed", "permission denied", "could not read username", "could not read password", "publickey", "returned error: 401", "returned error: 403"}},
		{"ssh", []string{"ssh:", "host key verification failed", "kex_exchange_identification", "ssh_exchange_identification"}},
		{"remote_ref", []string{"couldn't find remote ref", "no such ref", "not our ref", "repository not found", "does not appear to be a git repository"}},
		{"timeout", []string{"timed out", "timeout", "curl 28"}},
	} {
		if containsAny(message, kind.signals...) {
			return kind.name
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	return "unknown"
}

func containsAny(message string, signals ...string) bool {
	for _, signal := range signals {
		if strings.Contains(message, signal) {
			return true
		}
	}
	return false
}

func transientGitRemoteError(stderr string, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) || containsAny(strings.ToLower(stderr),
		"early eof", "unexpected disconnect", "remote end hung up unexpectedly",
		"connection reset", "connection timed out", "operation timed out", "temporary failure in name resolution",
		"connection closed by", "broken pipe", "gnutls_handshake", "curl 18", "curl 28", "curl 56", "curl 92",
		"returned error: 502", "returned error: 503", "returned error: 504")
}
