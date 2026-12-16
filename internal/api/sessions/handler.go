// Package sessions serves terminal sessions, lifecycle operations and their worktrees.
package sessions

import (
	"context"

	"github.com/ybz21/Roami/internal/api/command"
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/api/inbox"
	"github.com/ybz21/Roami/internal/api/race"
	"github.com/ybz21/Roami/internal/application"
	"github.com/ybz21/Roami/internal/project"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionlifecycle "github.com/ybz21/Roami/internal/session/lifecycle"
	"github.com/ybz21/Roami/internal/worktree"
)

type Handler struct {
	*State
	CLI           command.Runner
	Lifecycle     *sessionlifecycle.Store
	NativeBackend sessionbackend.SessionBackend
	Projects      *project.Store
	WT            *worktree.Service
	Races         *race.Store
	Ledger        application.SessionLedger
	Live          *LiveState
	Footprints    interface{ Record(string, int) }
	Prefs         interface{ Get() map[string]any }
	PublishEvent  func(inbox.PushPayload)
}

// State is shared by a node's request handlers and its background workers.
type State struct {
	lifecycleContext context.Context
	reviewWorkspaces reviewWorkspaceTable
	agentLink        *conversations.Linker
}

func NewState() State { return State{agentLink: conversations.NewLinker()} }

func (a *Handler) command() *command.Handler { return &command.Handler{CLI: a.CLI} }

func (a *Handler) sessionService(ctx context.Context) application.SessionService {
	return application.NewSessionsWithBackend(lifecycleRuntime(ctx), nil, nil, a.NativeBackend)
}

func (a *Handler) SessionActivity(row RosterItem) int64 { return a.Live.SessionActivity(row) }
