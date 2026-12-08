package worktree

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/procctl"
	"github.com/ybz21/Roami/internal/session/lifecycle"
)

// PreparedBase is opaque outside this package; callers can share a freshly fetched
// snapshot across race contestants without accepting an OID from the HTTP client.
type PreparedBase struct{ repo, base, remote, remoteBranch, oid string }

var (
	remoteHeadTimeouts  = [2]time.Duration{45 * time.Second, 45 * time.Second}
	remoteFetchTimeouts = [2]time.Duration{120 * time.Second, 120 * time.Second}
)

func (s *Service) PrepareBase(ctx context.Context, dir, base, remote string) (PreparedBase, error) {
	repo, e := s.ResolveRepo(ctx, dir)
	if e != nil {
		return PreparedBase{}, e
	}
	release, e := s.lock(ctx, repo)
	if e != nil {
		return PreparedBase{}, e
	}
	defer release()
	return s.freshBase(ctx, repo, strings.TrimSpace(base), strings.TrimSpace(remote))
}
func (s *Service) CreateFromBase(ctx context.Context, req CreateReq, prepared PreparedBase) (CreateResp, error) {
	return s.create(ctx, req, &prepared)
}

func (s *Service) freshBase(ctx context.Context, repo Repo, base, remote string) (PreparedBase, error) {
	label := base
	localBase := base
	if localBase == "" {
		localBase = s.defaultBase(ctx, repo)
	}
	if remote == "" && localBase != "" {
		if upstream, e := git(ctx, repo.Root, "config", "--get", "branch."+localBase+".remote"); e == nil && strings.TrimSpace(upstream) != "." {
			remote = strings.TrimSpace(upstream)
			if base != "" {
				if merge, e := git(ctx, repo.Root, "config", "--get", "branch."+base+".merge"); e == nil {
					base = strings.TrimPrefix(strings.TrimSpace(merge), "refs/heads/")
				}
			}
		}
	}
	if remote == "" {
		if _, e := git(ctx, repo.Root, "remote", "get-url", "origin"); e == nil {
			remote = "origin"
		} else {
			names, e := git(ctx, repo.Root, "remote")
			if e != nil {
				return PreparedBase{}, errf("REMOTE_UNRESOLVED", "cannot list remotes")
			}
			all := strings.Fields(names)
			if len(all) == 0 {
				if base == "" {
					base = localBase
				}
				if _, e := git(ctx, repo.Root, "check-ref-format", "refs/heads/"+base); e != nil {
					return PreparedBase{}, errf("BAD_BASE", "invalid local branch %q", base)
				}
				oid, e := git(ctx, repo.Root, "rev-parse", "--verify", "--end-of-options", "refs/heads/"+base+"^{commit}")
				if e != nil {
					return PreparedBase{}, errf("BAD_BASE", "cannot resolve local branch %q", base)
				}
				return PreparedBase{repo: repo.Root, base: base, oid: strings.TrimSpace(oid)}, nil
			}
			if len(all) != 1 {
				return PreparedBase{}, errf("REMOTE_REQUIRED", "select a remote before creating a task worktree")
			}
			remote = all[0]
		}
	}
	if _, e := git(ctx, repo.Root, "remote", "get-url", remote); e != nil {
		return PreparedBase{}, errf("REMOTE_UNRESOLVED", "unknown remote %q", remote)
	}
	if strings.HasPrefix(remote, "-") {
		return PreparedBase{}, errf("BAD_BASE", "invalid remote")
	}
	if base == "" {
		out, e := gitRemote(ctx, repo.Root, remote+"/HEAD", remoteHeadTimeouts,
			"ls-remote", "--symref", "--", remote, "HEAD")
		if e != nil {
			return PreparedBase{}, errf("FETCH_FAILED", "cannot resolve %s/HEAD: %v", remote, e)
		}
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, "ref: refs/heads/") {
				ref, _, _ := strings.Cut(strings.TrimPrefix(line, "ref: refs/heads/"), "\t")
				base = ref
				break
			}
		}
		if base == "" {
			base = localBase
		}
		label = base
	}
	if base == "" || strings.HasPrefix(base, "-") {
		return PreparedBase{}, errf("BASE_UNRESOLVED", "cannot determine remote default branch")
	}
	if _, e := git(ctx, repo.Root, "check-ref-format", "refs/heads/"+base); e != nil {
		return PreparedBase{}, errf("BAD_BASE", "invalid branch %q", base)
	}
	var random [16]byte
	if _, e := rand.Read(random[:]); e != nil {
		return PreparedBase{}, e
	}
	ref := "refs/roami/prepares/" + hex.EncodeToString(random[:])
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = git(cleanup, repo.Root, "update-ref", "-d", ref)
	}()
	_, e := gitRemote(ctx, repo.Root, remote+"/"+base, remoteFetchTimeouts,
		"fetch", "--progress", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-maintenance", "--", remote, "+refs/heads/"+base+":"+ref)
	if e != nil {
		return PreparedBase{}, errf("FETCH_FAILED", "cannot refresh %s/%s: %v", remote, base, e)
	}
	oid, e := git(ctx, repo.Root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if e != nil {
		return PreparedBase{}, errf("BAD_BASE", "fetched ref is not a commit")
	}
	oid = strings.TrimSpace(oid)
	if out, e := git(ctx, repo.Root, "update-ref", "refs/remotes/"+remote+"/"+base, oid); e != nil {
		return PreparedBase{}, errf("GIT_ERROR", "update tracking ref: %s", out)
	}
	return PreparedBase{repo: repo.Root, base: label, remote: remote, remoteBranch: base, oid: oid}, nil
}

func gitRemote(ctx context.Context, dir, target string, timeouts [2]time.Duration, args ...string) (string, error) {
	var failures []error
	for i, timeout := range timeouts {
		attempt := fmt.Sprintf("worktree git %s operation=%q repo=%q ref=%q attempt=%d",
			args[0], sessionlifecycle.OperationID(ctx), dir, target, i+1)
		log.Printf("%s result=running timeout=%s", attempt, timeout)
		started := time.Now()
		out, err := runGitRemote(ctx, dir, timeout, args...)
		elapsed := time.Since(started).Round(time.Millisecond)
		if err == nil {
			log.Printf("%s result=ok duration=%s", attempt, elapsed)
			return out, nil
		}
		detail := gitRemoteDetail(out, err)
		retry := i+1 < len(timeouts) && ctx.Err() == nil && transientGitRemoteError(detail, err)
		log.Printf("%s duration=%s retry=%t error=%q", attempt, elapsed, retry, detail)
		failures = append(failures, fmt.Errorf("attempt %d (%s): %s", i+1, elapsed, detail))
		if !retry {
			break
		}
	}
	return "", errors.Join(failures...)
}

func runGitRemote(ctx context.Context, dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := gitCommand(ctx, dir, args...)
	// Git transports and index-pack can outlive git and keep its output pipes open.
	procctl.SetProcessGroup(cmd)
	cmd.Cancel = func() error {
		procctl.SignalGroup(cmd.Process.Pid, true)
		return nil
	}
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return string(out), err
}

var gitRemoteURL = regexp.MustCompile(`[[:alpha:]][[:alnum:].+-]*://[^[:space:]'"<>]+`)

func gitRemoteDetail(output string, err error) string {
	detail := strings.TrimSpace(gitRemoteURL.ReplaceAllString(strings.ReplaceAll(output, "\r", "\n"), "<remote URL>"))
	if len(detail) > 2048 {
		detail = "… " + strings.ToValidUTF8(detail[len(detail)-2048:], "")
	}
	if detail == "" {
		return err.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err.Error() + "\n" + detail
	}
	return detail
}

func transientGitRemoteError(detail string, err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	detail = strings.ToLower(detail)
	for _, reason := range []string{"early eof", "unexpected disconnect", "remote end hung up unexpectedly",
		"connection reset", "connection timed out", "operation timed out", "temporary failure in name resolution",
		"connection closed by", "broken pipe", "gnutls_handshake", "curl 18", "curl 28", "curl 56", "curl 92", "returned error: 502",
		"returned error: 503", "returned error: 504"} {
		if strings.Contains(detail, reason) {
			return true
		}
	}
	return false
}
