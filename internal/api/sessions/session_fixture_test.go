package sessions

import (
	"github.com/ybz21/Roami/internal/api/race"
	"github.com/ybz21/Roami/internal/api/settings"
	"github.com/ybz21/Roami/internal/application"
	app "github.com/ybz21/Roami/internal/cli"
	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/project"
	life "github.com/ybz21/Roami/internal/session/lifecycle"
	"github.com/ybz21/Roami/internal/worktree"
)

func newSessionFixture(dataDir string) *Handler {
	meta := metadb.Open()
	state := NewState()
	h := &Handler{
		State: &state, Live: &LiveState{}, CLI: app.SessionClient{}, Ledger: application.NewSessionLedger(meta),
		WT: worktree.New(dataDir, meta), Projects: project.NewStore(dataDir, meta),
		Races: race.NewStore(dataDir, meta), Prefs: settings.NewPreferencesStore(dataDir),
	}
	if meta.OK() {
		h.Lifecycle = life.New(meta, meta.Info().Path)
		metadb.RetireLegacyFiles(dataDir)
	}
	h.WT.SetNativeSessionSource(h.ListNativeSummaries)
	return h
}
