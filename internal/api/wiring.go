package api

import (
	"github.com/ybz21/Roami/internal/api/activity"
	"github.com/ybz21/Roami/internal/api/agent"
	"github.com/ybz21/Roami/internal/api/command"
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/git"
	"github.com/ybz21/Roami/internal/api/inbox"
	"github.com/ybz21/Roami/internal/api/projects"
	"github.com/ybz21/Roami/internal/api/sessions"
	"github.com/ybz21/Roami/internal/api/settings"
	"github.com/ybz21/Roami/internal/application"
)

func (a *API) gitRoutes() *git.Handler {
	return &git.Handler{WT: a.WT, InvalidateProjects: a.projectList.Invalidate}
}

func (a *API) activityRoutes() *activity.Handler {
	return &activity.Handler{Projects: a.Projects, WT: a.WT, Footprints: a.Footprints, GitFootprints: a.GitFootprints, Journal: a.Journal}
}

func (a *API) agentRoutes() *agent.Handler {
	return &agent.Handler{AgentProviders: a.AgentProviders, AgentVerification: a.AgentVerification}
}

func (a *API) commandRoutes() *command.Handler { return &command.Handler{CLI: a.CLI} }

func (a *API) conversationsRoutes() *conversations.Handler {
	return &conversations.Handler{Sessions: a.sessionsRoutes(), Lifecycle: a.Lifecycle}
}

func (a *API) inboxRoutes() *inbox.Handler {
	h := &inbox.Handler{Events: &a.Events, Inbox: a.Inbox, Push: a.Push}
	if a.Prefs != nil {
		h.Prefs = a.Prefs
	}
	return h
}

func (a *API) projectsRoutes() *projects.Handler {
	return &projects.Handler{CLI: a.CLI, Projects: a.Projects, WT: a.WT, Races: a.Races,
		Cache: &a.projectList, Sessions: a.sessionsRoutes()}
}

func (a *API) okrRoutes() *projects.OKRHandler {
	return &projects.OKRHandler{CLI: a.CLI, Projects: a.Projects, ProjectOKR: a.ProjectOKR,
		Meta: legacyMetaReader{meta: a.Meta}, GitHub: a.projectOKRGitHub}
}

func (a *API) searchRoutes() *projects.SearchHandler {
	return &projects.SearchHandler{CLI: a.CLI, Projects: a.Projects, WT: a.WT, FileIndex: a.FileIndex}
}

// Install NativeBackend before starting the background loops, which retain this handler.
func (a *API) sessionsRoutes() *sessions.Handler {
	h := &sessions.Handler{State: &a.sessionState, CLI: a.CLI, Lifecycle: a.Lifecycle, Live: &a.Live,
		Ledger: application.NewSessionLedger(a.Meta), NativeBackend: a.NativeBackend, Projects: a.Projects, WT: a.WT, Races: a.Races,
		Footprints: a.Footprints, PublishEvent: a.inboxRoutes().PublishSessionEvent}
	if a.Prefs != nil {
		h.Prefs = a.Prefs
	}
	return h
}

func (a *API) settingsRoutes() *settings.Handler {
	return &settings.Handler{CLI: a.CLI, Prefs: a.Prefs, Speech: a.Speech, Workspace: a.Workspace}
}
