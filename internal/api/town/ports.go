package town

import "context"

// CommitFact is a read-only projection of a git commit from the host archive.
type CommitFact struct {
	OID     string
	At      int64
	Repo    string
	Subject string
	IsMerge bool
}

// PRFact is a read-only projection of a GitHub PR activity record from the host archive.
type PRFact struct {
	Repo   string
	Number int
	Action string // "authored" | "reviewed" | "merged"
	At     int64
}

// ActivitySource is the read-only port through which town settles real work events.
// Implementations are injected from internal/api/wiring.go; any error degrades gracefully.
type ActivitySource interface {
	CommitsSince(ctx context.Context, sinceUnix int64) ([]CommitFact, error)
	PRsSince(ctx context.Context, sinceUnix int64) ([]PRFact, error)
	DailyTodosCleared(day string) (cleared bool, count int, err error)
	AIDialogueCount(day string) (int, error)
}
