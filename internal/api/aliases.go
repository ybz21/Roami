package api

import (
	"database/sql"

	"github.com/ybz21/Roami/internal/api/activity"
	"github.com/ybz21/Roami/internal/api/agent"
	"github.com/ybz21/Roami/internal/api/files"
	"github.com/ybz21/Roami/internal/api/inbox"
	"github.com/ybz21/Roami/internal/api/sessions"
	"github.com/ybz21/Roami/internal/api/settings"
)

type (
	AIFootprint            = activity.AIFootprint
	GitDayFootprint        = activity.GitDayFootprint
	PushPayload            = inbox.PushPayload
	OpenAISpeech           = settings.OpenAISpeech
	VolcanoSpeech          = settings.VolcanoSpeech
	SpeechConfig           = settings.SpeechConfig
	WorkspaceFile          = settings.WorkspaceFile
	WorkspaceState         = settings.WorkspaceState
	WorkspaceChange        = settings.WorkspaceChange
	AgentVerificationStore = agent.AgentVerificationStore
	AIFootprintStore       = activity.AIFootprintStore
	GitFootprintStore      = activity.GitFootprintStore
	DailyJournalStore      = activity.DailyJournalStore
	DayProjectCount        = activity.DayProjectCount
	AgentNotice            = inbox.AgentNotice
	AgentDeliveryOutcome   = inbox.AgentDeliveryOutcome
	EventHub               = inbox.EventHub
	InboxStore             = inbox.InboxStore
	PushStore              = inbox.PushStore
	PreferencesStore       = settings.PreferencesStore
	SpeechStore            = settings.SpeechStore
	WorkspaceStore         = settings.WorkspaceStore
)

func NewAgentVerificationStore(dataDir string) *AgentVerificationStore {
	return agent.NewAgentVerificationStore(dataDir)
}

func NewAIFootprintStore(dataDir string) *AIFootprintStore {
	return activity.NewAIFootprintStore(dataDir)
}

func NewGitFootprintStore(dataDir string) *GitFootprintStore {
	return activity.NewGitFootprintStore(dataDir)
}

func NewDailyJournalStore(dataDir string) *DailyJournalStore {
	return activity.NewDailyJournalStore(dataDir)
}

func NewPushStore(dataDir string) *PushStore { return inbox.NewPushStore(dataDir) }

func NewPreferencesStore(dataDir string) *PreferencesStore {
	return settings.NewPreferencesStore(dataDir)
}

func NewSpeechStore(dataDir string) *SpeechStore { return settings.NewSpeechStore(dataDir) }

func NewWorkspaceStore(dataDir string) *WorkspaceStore { return settings.NewWorkspaceStore(dataDir) }

func ValidAgentNotice(notice AgentNotice) bool { return inbox.ValidAgentNotice(notice) }

func SanitizeSessionName(name string) string { return sessions.SanitizeSessionName(name) }

var ErrBadPath = files.ErrBadPath

func ValidateDownloadPath(raw string) (string, error) { return files.ValidateDownloadPath(raw) }

func NewInboxStore(dataDir string, db func() *sql.DB) *InboxStore {
	return inbox.NewInboxStore(dataDir, db)
}
