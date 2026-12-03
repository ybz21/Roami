package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"regexp"

	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

const claudeModelRecoveryBytes = 64 << 20

var claudeObservedModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,199}$`)

func ClaudeBoundModelSuffix(data []byte, state record.Lifecycle, result record.Result, models ...string) ([]byte, bool) {
	for offset := 0; offset < len(data); {
		end := bytes.IndexByte(data[offset:], '\n')
		if end < 0 {
			return nil, false
		}
		line := data[offset : offset+end]
		var entry claudeInterruptedRecord
		if json.Unmarshal(line, &entry) != nil {
			return nil, false
		}
		if entry.Type == "user" && !entry.Meta && !entry.Sidechain && !entry.Compact && entry.PromptID == state.TurnID &&
			entry.SessionID == state.Binding.ProviderID && entry.Cwd == state.Binding.Directory &&
			ClaudeInputHash(claudeReportText(entry.Message.Content), state.PromptHash) == state.PromptHash {
			if claudeSameModelSuffix(data[offset:], state.Binding, state.TurnID, state.PromptHash, result.Summary, result.FinishedMS, models...) {
				return data[offset:], true
			}
			return nil, true
		}
		offset += end + 1
	}
	return nil, false
}

func ClaudeObservedModelCheckpoint(state record.Lifecycle, result record.Result, models ...string) (record.ClaudeModelAnchor, string, bool) {
	binding := state.Binding
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil || info.Size() == 0 {
		return record.ClaudeModelAnchor{}, "", false
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return record.ClaudeModelAnchor{}, "", false
	}
	defer file.Close()
	anchor, ok := claudeModelSnapshot(file, info, info.Size())
	if !ok {
		return record.ClaudeModelAnchor{}, "", false
	}
	for window := int64(128 << 10); ; window *= 2 {
		start := max(0, info.Size()-window)
		data, err := io.ReadAll(io.NewSectionReader(file, start, info.Size()-start))
		if err != nil || int64(len(data)) != info.Size()-start {
			return record.ClaudeModelAnchor{}, "", false
		}
		if start > 0 {
			boundary := bytes.IndexByte(data, '\n')
			if boundary < 0 {
				data = nil
			} else {
				data = data[boundary+1:]
			}
		}
		if suffix, found := ClaudeBoundModelSuffix(data, state, result, models...); found {
			if suffix == nil {
				return record.ClaudeModelAnchor{}, "", false
			}
			if after, err := os.Lstat(path); err != nil || !sameClaudeInputFile(info, after) || !process.Stopped(binding) {
				return record.ClaudeModelAnchor{}, "", false
			}
			digest := sha256.Sum256(suffix)
			return anchor, hex.EncodeToString(digest[:]), true
		}
		if start == 0 || window >= claudeModelRecoveryBytes {
			return record.ClaudeModelAnchor{}, "", false
		}
	}
}
