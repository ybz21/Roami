package sessmeta

import "database/sql"

const unrestoredSession = `id=? AND status='dead'
	AND COALESCE(NULLIF(backend,''),'tmux') IN ('native','tmux')
	AND NOT EXISTS (SELECT 1 FROM sessions r WHERE r.restored_from=sessions.id)`

func (s *Store) DormantCloseStamp(session string) (string, error) {
	db, err := s.db()
	if err != nil {
		return "", err
	}
	var stamp string
	err = db.QueryRow(`SELECT IFNULL(died_at,'')
		FROM sessions WHERE `+unrestoredSession+` AND died_reason='host-restart'`, session).
		Scan(&stamp)
	return stamp, err
}

// CloseDormant preserves history and can be replayed after a worker restart.
func (s *Store) CloseDormant(session, diedAt string) error {
	db, err := s.db()
	if err != nil {
		return err
	}
	result, err := db.Exec(`UPDATE sessions SET died_reason='killed'
		WHERE `+unrestoredSession+` AND died_reason IN ('host-restart','killed') AND IFNULL(died_at,'')=?`,
		session, diedAt)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}
