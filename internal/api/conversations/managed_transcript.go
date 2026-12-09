package conversations

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/pi"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func (a *Handler) terminalTranscriptBinding(ctx context.Context, name, executor string) (string, bool) {
	observed, ok := a.Sessions.NativeSession(ctx, name)
	if !ok {
		return "", false
	}
	return TerminalTranscriptBinding(observed, executor)
}

func TerminalTranscriptBinding(observed sessionbackend.SessionState, executor string) (string, bool) {
	binding, managed := terminalTranscriptProviderBinding(observed, executor)
	if binding.ProviderID == "" {
		return "", managed
	}
	provider := binding.ProviderID
	root, suffix := codexSessionsRoot(), "-"+provider+".jsonl"
	if executor == "claude" {
		root, suffix = claudeTranscriptRoot(), provider+".jsonl"
	} else if executor == "pi" {
		root, suffix = piSessionsRoot(), "_"+provider+".jsonl"
		if binding.ProviderHome != "" {
			root = filepath.Join(binding.ProviderHome, "sessions")
		}
	}
	file := providerTranscriptFile(root, suffix, executor == "claude")
	if executor == "pi" {
		if header, ok := piHeader(file); !ok || header.ID != provider {
			return "", true
		}
	}
	return file, true
}

func terminalTranscriptProviderBinding(observed sessionbackend.SessionState, executor string) (agentlifecycle.TranscriptBinding, bool) {
	binding, managed, err := agentlifecycle.SessionTranscriptBinding(runtime.NewReadOnly().DataDir, observed, executor)
	if err != nil {
		return agentlifecycle.TranscriptBinding{}, managed
	}
	validID := codexSessionID.MatchString(binding.ProviderID)
	if executor == "claude" {
		validID = uuidLike.MatchString(binding.ProviderID)
	} else if executor == "pi" {
		validID = pi.ValidConversationID(binding.ProviderID)
	}
	if !validID {
		return agentlifecycle.TranscriptBinding{}, managed
	}
	return binding, managed
}

func terminalTranscriptProvider(observed sessionbackend.SessionState, executor string) (string, bool) {
	binding, managed := terminalTranscriptProviderBinding(observed, executor)
	return binding.ProviderID, managed
}

func providerTranscriptFile(root, suffix string, exact bool) string {
	found := ""
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() {
			return nil
		}
		matches := strings.HasSuffix(entry.Name(), suffix)
		if exact {
			matches = entry.Name() == suffix
		}
		if !matches {
			return nil
		}
		if found != "" {
			found = ""
			return fs.SkipAll
		}
		found = path
		return nil
	})
	return found
}

func transcriptFileWithin(root, file string) bool {
	relative, err := filepath.Rel(filepath.Clean(root), filepath.Clean(file))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}
