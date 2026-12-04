package sessmeta

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	metadb "github.com/ybz21/Roami/internal/storage"
)

// Applying holds the runtime writer reservation (or prevents first registration)
// until the meta.db deletion commits.
func dormantTeamSessions(paths metadb.Paths, applying bool) (map[string]bool, func(), error) {
	empty := func() {}
	releaseCatalog := empty
	if applying {
		var err error
		releaseCatalog, err = paths.Lock("catalog", true)
		if err != nil {
			return nil, nil, err
		}
	}
	catalog, err := paths.Catalog()
	if err != nil {
		releaseCatalog()
		return nil, nil, err
	}
	for _, entry := range catalog.Databases {
		if entry.ID != "agent-runtime" {
			continue
		}
		releaseCatalog()
		path := filepath.Join(paths.Database, "agents", "runtime.db")
		if entry.Path != "agents/runtime.db" || entry.Owner != "python-agent" || entry.Kind != "agent" {
			return nil, nil, fmt.Errorf("invalid agent runtime catalog entry")
		}
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) && entry.State == "pending" && !applying {
				return nil, empty, nil
			}
			return nil, nil, fmt.Errorf("team session ledger: %w", err)
		}
		sessions, release, err := readDormantTeamSessions(path, applying)
		if err != nil {
			return nil, nil, fmt.Errorf("team session ledger: %w", err)
		}
		return sessions, release, nil
	}
	return nil, releaseCatalog, nil
}

func readDormantTeamSessions(path string, applying bool) (map[string]bool, func(), error) {
	uri := url.URL{Scheme: "file", Path: path}
	options := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(1000)"}}
	if applying {
		options.Set("mode", "rw")
		options.Set("_txlock", "immediate")
	}
	uri.RawQuery = options.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, nil, err
	}
	tx, err := db.Begin()
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	release := func() { _ = tx.Rollback(); _ = db.Close() }
	sessions, err := teamSessionIDs(tx)
	if err != nil {
		release()
		return nil, nil, err
	}
	if !applying {
		release()
		return sessions, func() {}, nil
	}
	return sessions, release, nil
}

func teamSessionIDs(tx *sql.Tx) (map[string]bool, error) {
	var version int
	if err := tx.QueryRow("SELECT MAX(version) FROM schema_meta").Scan(&version); err != nil {
		return nil, err
	}
	sessions := map[string]bool{}
	ledgers := []struct {
		since int
		query string
	}{
		{21, `SELECT id FROM swarm_member_instances
			UNION SELECT n.id FROM native_sessions n JOIN swarm_member_instances i ON i.conversation_id=n.conversation_id`},
		{31, `SELECT session_id FROM swarm_member_provider_generations`},
	}
	for _, ledger := range ledgers {
		if version < ledger.since {
			continue
		}
		rows, err := tx.Query(ledger.query)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			sessions[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return sessions, nil
}
