package worktree

import "time"

type RemoteBudget struct {
	HeadAttemptTimeout  time.Duration
	HeadAttempts        int
	FetchAttemptTimeout time.Duration
	FetchAttempts       int
	SyncTimeout         time.Duration
	LocalOverhead       time.Duration
}

func DefaultRemoteBudget() RemoteBudget {
	return RemoteBudget{
		HeadAttemptTimeout:  45 * time.Second,
		HeadAttempts:        2,
		FetchAttemptTimeout: 120 * time.Second,
		FetchAttempts:       2,
		SyncTimeout:         45 * time.Second,
		LocalOverhead:       30 * time.Second,
	}
}

func (b RemoteBudget) headTimeout() time.Duration {
	return b.HeadAttemptTimeout * time.Duration(b.HeadAttempts)
}

func (b RemoteBudget) fetchTimeout() time.Duration {
	return b.FetchAttemptTimeout * time.Duration(b.FetchAttempts)
}

func (b RemoteBudget) WorkspaceTimeout() time.Duration {
	return b.headTimeout() + b.fetchTimeout() + b.LocalOverhead
}

func (b RemoteBudget) HTTPTimeout() time.Duration {
	return max(b.WorkspaceTimeout(), b.SyncRequestTimeout())
}

func (b RemoteBudget) SyncRequestTimeout() time.Duration {
	return b.SyncTimeout + b.LocalOverhead
}
