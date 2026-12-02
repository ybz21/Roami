package sessmeta

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ybz21/Roami/internal/terminal/log"
)

// TerminalLogLifetime uses the full ledger. Dormant listing limits and restoration
// projections do not change whether a host-restart session is protected. An
// old OOM count can outlive its victim, so it is insufficient evidence of closure.
func TerminalLogLifetime(ctx context.Context, db *sql.DB, session string) (terminallog.Lifetime, error) {
	var created, ended string
	err := db.QueryRowContext(ctx, `SELECT IFNULL(created_at,''), IFNULL(died_at,'')
		FROM sessions WHERE id=? AND status='dead' AND died_reason='killed'
		AND ((IFNULL(backend,'tmux')='tmux' AND IFNULL(tmux_epoch,'')<>'')
		  OR (backend='native' AND IFNULL(host_instance_id,'')<>''))`, session).Scan(&created, &ended)
	if errors.Is(err, sql.ErrNoRows) {
		return terminallog.Lifetime{}, nil
	}
	if err != nil {
		return terminallog.Lifetime{}, err
	}
	start, startErr := time.Parse(time.RFC3339, created)
	end, endErr := time.Parse(time.RFC3339, ended)
	if startErr != nil || endErr != nil || end.Before(start) {
		return terminallog.Lifetime{}, nil
	}
	return terminallog.Lifetime{Created: start, Ended: end}, nil
}
