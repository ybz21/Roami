package worktree

import (
	"context"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
)

const remoteHeadTTL = 30 * time.Second

type remoteHeadKey struct {
	commonDir, remote, url string
}

func (k remoteHeadKey) flightKey() string {
	return k.commonDir + "\x00" + k.remote + "\x00" + k.url
}

type remoteHeadEntry struct {
	branch  string
	expires time.Time
}

func (s *Service) remoteHead(ctx context.Context, repo Repo, key remoteHeadKey, refresh bool) (string, error) {
	s.mu.Lock()
	now := time.Now()
	for k, entry := range s.remoteHeads {
		if !entry.expires.IsZero() && !now.Before(entry.expires) {
			delete(s.remoteHeads, k)
		}
	}
	entry := s.remoteHeads[key]
	if entry != nil && entry.branch != "" {
		if !refresh {
			branch := entry.branch
			s.mu.Unlock()
			return branch, nil
		}
		s.remoteHeadReads.Forget(key.flightKey())
		entry = nil
	}
	if entry == nil {
		entry = &remoteHeadEntry{}
		s.remoteHeads[key] = entry
	}
	result := s.remoteHeadReads.DoChan(key.flightKey(), func() (any, error) {
		budget := DefaultRemoteBudget()
		flight, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget.headTimeout()+budget.LocalOverhead)
		defer cancel()
		branch, err := readRemoteHead(flight, repo, key.remote, budget)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.remoteHeads[key] == entry {
			if err != nil {
				delete(s.remoteHeads, key)
				s.remoteHeadReads.Forget(key.flightKey())
			} else {
				entry.branch, entry.expires = branch, time.Now().Add(remoteHeadTTL)
			}
		}
		return branch, err
	})
	s.mu.Unlock()
	return awaitRemote(ctx, result)
}

func readRemoteHead(ctx context.Context, repo Repo, remote string, budget RemoteBudget) (string, error) {
	out, err := gitRemote(ctx, repo.Root, remote, "", budget.HeadAttempts, budget.HeadAttemptTimeout,
		"ls-remote", "--symref", "--", remote, "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if value, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if branch, ref, _ := strings.Cut(value, "\t"); branch != "" && ref == "HEAD" {
				return branch, nil
			}
		}
	}
	return "", remoteFailure(remote, "", "ls-remote", "remote_ref", "remote HEAD does not identify a branch")
}

func awaitRemote(ctx context.Context, result <-chan singleflight.Result) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case reply := <-result:
		if reply.Err != nil {
			return "", reply.Err
		}
		return reply.Val.(string), nil
	}
}
