// Package settings serves preferences, workspace state, speech and memory controls.
package settings

import "context"

type Handler struct {
	Prefs     *PreferencesStore
	Workspace *WorkspaceStore
	Speech    *SpeechStore
	CLI       interface {
		RunCtx(context.Context, ...string) (string, error)
	}
}
