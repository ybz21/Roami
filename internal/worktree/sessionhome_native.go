package worktree

import (
	"context"

	"github.com/ybz21/Roami/internal/session/backend"
)

type nativeSessionsKey struct{}
type sessionHomesKey struct{}

// WithSessionHomes shares a single live and dormant observation across repository reads.
func (s *Service) WithSessionHomes(ctx context.Context) context.Context {
	return context.WithValue(ctx, sessionHomesKey{}, s.sessionHomes(ctx))
}

// WithNativeSessions resolves native homes from the same session list as the caller.
func (s *Service) WithNativeSessions(ctx context.Context, rows []sessionbackend.SessionSummary) context.Context {
	return context.WithValue(ctx, nativeSessionsKey{}, s.resolveNativeHomes(ctx, rows))
}

func (s *Service) SetNativeSessionSource(source func(context.Context) []sessionbackend.SessionSummary) {
	s.nativeSessions = source
}

func (s *Service) nativeHomes(ctx context.Context) []sessionHome {
	if homes, ok := ctx.Value(nativeSessionsKey{}).([]sessionHome); ok {
		return homes
	}
	if s.nativeSessions == nil {
		return nil
	}
	return s.resolveNativeHomes(ctx, s.nativeSessions(ctx))
}

func (s *Service) resolveNativeHomes(ctx context.Context, rows []sessionbackend.SessionSummary) []sessionHome {
	if len(rows) == 0 {
		return nil
	}
	recorded := s.homes.recordedNativeHomes(ctx)
	homes := make([]sessionHome, 0, len(rows))
	for _, row := range rows {
		if (row.Backend != sessionbackend.BackendNative && row.Backend != sessionbackend.BackendAgentAPI) || row.Status == sessionbackend.StatusExited {
			continue
		}
		home := recorded[[2]string{row.ID, row.HostInstanceID}]
		if home == "" {
			s.homes.mu.Lock()
			home = s.homes.pending[row.ID]
			s.homes.mu.Unlock()
		}
		if home == "" {
			home = row.HomeDir
		}
		if home == "" {
			home = row.Dir // hosts predating homeDir
		}
		if home != "" {
			homes = append(homes, sessionHome{ID: row.ID, Name: row.ID, Home: canonical(home)})
		}
	}
	return homes
}

func (h *homeStore) recordedNativeHomes(ctx context.Context) map[[2]string]string {
	if !h.db.OK() {
		return nil
	}
	rows, err := h.db.SQL().QueryContext(ctx, `SELECT id,host_instance_id,COALESCE(NULLIF(home_dir,''),initial_cwd,'')
		FROM sessions WHERE backend='native' AND status='live' AND host_instance_id<>''`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	homes := map[[2]string]string{}
	for rows.Next() {
		var id, host, home string
		if rows.Scan(&id, &host, &home) == nil && home != "" {
			homes[[2]string{id, host}] = home
		}
	}
	return homes
}
