package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/output"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

type claudeReportRecord struct {
	Type       string `json:"type"`
	SessionID  string `json:"sessionId"`
	PromptID   string `json:"promptId"`
	Cwd        string `json:"cwd"`
	Sidechain  bool   `json:"isSidechain"`
	Meta       bool   `json:"isMeta"`
	Compact    bool   `json:"isCompactSummary"`
	Timestamp  string `json:"timestamp"`
	Attachment struct {
		Type string `json:"type"`
	} `json:"attachment"`
	Message struct {
		Content    json.RawMessage `json:"content"`
		StopReason string          `json:"stop_reason"`
		Model      string          `json:"model"`
		Role       string          `json:"role"`
		Usage      *struct {
			Input  *int64 `json:"input_tokens"`
			Output *int64 `json:"output_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

type claudeReportSnapshot struct {
	Format           int
	Path             string
	Size             int64
	ModifiedNS       int64
	Device, Inode    uint64
	ProviderID       string
	PromptID         string
	PromptHash       string
	Directory        string
	Offset           int64
	Prefix, Boundary [32]byte
	DigestState      []byte
	Matched          bool
	Progress         *execrecord.ReportedProgress
	Observation      claudeToolErrorState
	ActivityKnown    bool
	ActivityMS       int64
}

func transcriptAnchor(file *os.File, start, end int64) ([32]byte, error) {
	data := make([]byte, end-start)
	if len(data) != 0 {
		if _, err := file.ReadAt(data, start); err != nil {
			return [32]byte{}, err
		}
	}
	return sha256.Sum256(data), nil
}

func (s *claudeReportSnapshot) anchors(file *os.File) ([32]byte, [32]byte, error) {
	const window = 4096
	prefix, err := transcriptAnchor(file, 0, min(window, s.Offset))
	if err != nil {
		return [32]byte{}, [32]byte{}, err
	}
	boundary, err := transcriptAnchor(file, max(0, s.Offset-window), s.Offset)
	return prefix, boundary, err
}

func claudeReportText(raw json.RawMessage) string {
	var scalar string
	if json.Unmarshal(raw, &scalar) == nil {
		return scalar
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	parts := []string{}
	for _, block := range blocks {
		if block.Type == "text" {
			parts = append(parts, block.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func reportDirectory(root, value string) (string, bool) {
	directory, err := execrecord.CanonicalDirectory(value)
	if err != nil {
		return "", false
	}
	relative, err := filepath.Rel(root, directory)
	return directory, err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}

func ownedClaudeTranscriptPath(binding execrecord.SessionBinding) (string, os.FileInfo) {
	if !execrecord.ConversationID.MatchString(binding.ProviderID) {
		return "", nil
	}
	home := binding.ProviderHome
	if home == "" {
		home = os.Getenv("CLAUDE_CONFIG_DIR")
	}
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", nil
		}
		home = filepath.Join(user, ".claude")
	}
	root, err := filepath.EvalSymlinks(filepath.Join(home, "projects"))
	if err != nil {
		return "", nil
	}
	paths, err := filepath.Glob(filepath.Join(root, "*", binding.ProviderID+".jsonl"))
	if err != nil || len(paths) != 1 {
		return "", nil
	}
	path := paths[0]
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return "", nil
	}
	if !fsguard.OwnedByCurrentUser(info) {
		return "", nil
	}
	return path, info
}

func ClaudeReportedProgress(binding execrecord.SessionBinding, turn, promptHash, launchDir string) *execrecord.ReportedProgress {
	progress, _ := claudeReportedState(binding, turn, promptHash, launchDir)
	return progress
}

func claudeReportedState(binding execrecord.SessionBinding, turn, promptHash, launchDir string) (*execrecord.ReportedProgress, *execrecord.ReportedToolError) {
	progress, report, _ := ClaudeReport(binding, turn, promptHash, launchDir)
	return progress, report
}

func ClaudeReport(binding execrecord.SessionBinding, turn, promptHash, launchDir string) (*execrecord.ReportedProgress, *execrecord.ReportedToolError, *execrecord.NativeToolActivity) {
	return readClaudeReport(binding, turn, promptHash, launchDir, false, true)
}

var claudeLocalExitCommand = regexp.MustCompile(`^<command-name>/exit</command-name>\n[ \t]*<command-message>exit</command-message>\n[ \t]*<command-args></command-args>$`)

func claudeLocalExitReceipt(value string) bool {
	return value == "<local-command-stdout>Bye!</local-command-stdout>" ||
		value == "<local-command-stdout>Goodbye!</local-command-stdout>"
}

func claudeReportWithExit(binding execrecord.SessionBinding, turn, promptHash, launchDir string, stoppedIdle bool) (*execrecord.ReportedProgress, *execrecord.ReportedToolError, *execrecord.NativeToolActivity) {
	return readClaudeReport(binding, turn, promptHash, launchDir, stoppedIdle, false)
}

func readClaudeReport(binding execrecord.SessionBinding, turn, promptHash, launchDir string, stoppedIdle, incremental bool) (*execrecord.ReportedProgress, *execrecord.ReportedToolError, *execrecord.NativeToolActivity) {
	if turn == "" || promptHash == "" {
		return nil, nil, nil
	}
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil {
		return nil, nil, nil
	}
	device, inode, identified := fsguard.FileIdentity(info)
	snapshot := claudeReportSnapshot{
		Format: 4, Path: path, Size: info.Size(), ModifiedNS: info.ModTime().UnixNano(),
		Device: device, Inode: inode, ProviderID: binding.ProviderID, PromptID: turn,
		PromptHash: promptHash, Directory: binding.Directory, ActivityKnown: true,
		Observation: claudeToolErrorState{Tools: map[string]string{}, ClassifierErrors: map[string]int{}},
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return nil, nil, nil
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameClaudeInputFile(info, opened) {
		return nil, nil, nil
	}
	hash := sha256.New()
	cache := filepath.Join(launchDir, "reported-progress.json")
	var previous claudeReportSnapshot
	if incremental && identified && journal.Read(cache, &previous) == nil &&
		previous.Format == snapshot.Format && previous.Path == path && previous.Device == device && previous.Inode == inode &&
		previous.ProviderID == binding.ProviderID && previous.PromptID == turn && previous.PromptHash == promptHash &&
		previous.Directory == binding.Directory && previous.Offset > 0 && previous.Offset <= previous.Size &&
		previous.Observation.Tools != nil && previous.Observation.ClassifierErrors != nil &&
		(previous.Size < snapshot.Size || previous.Size == snapshot.Size && previous.ModifiedNS == snapshot.ModifiedNS) {
		prefix, boundary, anchorErr := previous.anchors(file)
		if anchorErr == nil && prefix == previous.Prefix && boundary == previous.Boundary {
			if err := hash.(encoding.BinaryUnmarshaler).UnmarshalBinary(previous.DigestState); err == nil {
				snapshot.Offset = previous.Offset
				snapshot.Matched, snapshot.Progress = previous.Matched, previous.Progress
				snapshot.Observation = previous.Observation
				snapshot.ActivityKnown, snapshot.ActivityMS = previous.ActivityKnown, previous.ActivityMS
			}
		}
	}
	scanner := transcriptLines(io.NewSectionReader(file, snapshot.Offset, info.Size()-snapshot.Offset))
	matched, progress := snapshot.Matched, snapshot.Progress
	observation := snapshot.Observation
	valid := true
	var exitPrompt, exitDirectory string
	exitPhase := 0
	activityKnown, activityMS := snapshot.ActivityKnown, snapshot.ActivityMS
	startOffset := snapshot.Offset
	for scanner.Scan() {
		raw := scanner.Bytes()
		line := bytes.TrimSpace(raw)
		var record claudeReportRecord
		if len(line) > 0 && (!utf8.Valid(line) || json.Unmarshal(line, &record) != nil) {
			valid = false
			break
		}
		hash.Write(raw)
		snapshot.Offset += int64(len(raw))
		if len(line) == 0 {
			continue
		}
		if stoppedIdle && matched && progress != nil {
			owner := record.Type == "user" && !record.Sidechain && !record.Compact &&
				record.SessionID == binding.ProviderID && record.PromptID != "" && record.PromptID != turn
			if exitPhase > 0 || owner && record.Meta && claudeReportText(record.Message.Content) == ClaudeLocalCommandCaveat {
				var local string
				if !owner || json.Unmarshal(record.Message.Content, &local) != nil {
					valid = false
					break
				}
				switch {
				case exitPhase == 0 && claudeInputDirectory(binding, record.Cwd):
					exitPrompt, exitDirectory, exitPhase = record.PromptID, record.Cwd, 1
				case exitPhase == 1 && !record.Meta && record.PromptID == exitPrompt && record.Cwd == exitDirectory && claudeLocalExitCommand.MatchString(local):
					exitPhase = 2
				case exitPhase == 2 && !record.Meta && record.PromptID == exitPrompt && record.Cwd == exitDirectory && claudeLocalExitReceipt(local):
					exitPhase = 3
				default:
					valid = false
				}
				if !valid {
					break
				}
				continue
			}
		}
		if record.Type == "user" || record.Type == "assistant" || record.Type == "api-request" || record.Type == "api-request-shape" || record.Type == "api-request-blob" || record.Type == "attachment" && record.Attachment.Type == "queued_command" {
			stamp, problem := time.Parse(time.RFC3339Nano, record.Timestamp)
			if problem != nil {
				activityKnown = false
			} else {
				// A later timed action also bounds earlier untimed diagnostics.
				activityKnown = true
				if stamp.UnixMilli() > activityMS {
					activityMS = stamp.UnixMilli()
				}
			}
		}
		if record.Sidechain || record.Type != "user" && record.Type != "assistant" {
			if matched && record.Sidechain {
				observation.Incomplete = true
			}
			continue
		}
		if record.SessionID != binding.ProviderID {
			valid = false
			break
		}
		text := claudeReportText(record.Message.Content)
		if record.Type == "user" && !record.Meta && !record.Compact && text != "" {
			if matched && record.PromptID != turn {
				valid = false
				break
			}
			if matched {
				observation.Incomplete = true
			}
			if matched && ClaudeInputHash(text, promptHash) != promptHash {
				observation.Discarded = true
				observation.Report = nil
			}
			if record.PromptID == turn && ClaudeInputHash(text, promptHash) == promptHash {
				_, ok := reportDirectory(binding.Directory, record.Cwd)
				if !ok {
					valid = false
					break
				}
				matched = true
			}
		}
		if matched && (record.PromptID == "" || record.PromptID == turn) {
			observation.observe(binding, turn, record)
		} else if matched {
			observation.Incomplete = true
		}
		if matched && record.Type == "assistant" && record.Message.StopReason == "end_turn" && text != "" {
			directory, ok := reportDirectory(binding.Directory, record.Cwd)
			if !ok {
				valid = false
				break
			}
			progress = &execrecord.ReportedProgress{Source: "provider_transcript", Summary: output.Truncate(text, 32000), Directory: directory, ProviderID: binding.ProviderID, PromptID: turn, ObservedMS: info.ModTime().UnixMilli()}
		}
	}
	if !stableClaudeTranscript(path, file, info) {
		return nil, nil, nil
	}
	// Only advisory observations use the checkpoint. Recovery verifies the entire transcript.
	if incremental && identified && valid && snapshot.Offset > 0 &&
		(snapshot.Offset != startOffset || snapshot.Size != previous.Size || snapshot.ModifiedNS != previous.ModifiedNS) {
		snapshot.Matched, snapshot.Progress, snapshot.Observation = matched, progress, observation
		snapshot.ActivityKnown, snapshot.ActivityMS = activityKnown, activityMS
		snapshot.Prefix, snapshot.Boundary, err = snapshot.anchors(file)
		snapshot.DigestState, _ = hash.(encoding.BinaryMarshaler).MarshalBinary()
		if err == nil && stableClaudeTranscript(path, file, info) {
			_ = journal.Write(cache, snapshot)
		}
	}
	if !valid || scanner.Err() != nil || (exitPhase != 0 && exitPhase != 3) {
		return nil, nil, nil
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if progress != nil {
		progress.SourceDigest = digest
		progress.ObservedMS = info.ModTime().UnixMilli()
		if activityKnown {
			progress.ActivityMS = activityMS
		}
	}
	var activity *execrecord.NativeToolActivity
	if matched && !observation.Discarded && !observation.Incomplete && observation.Activity.LastToolResultMS > 0 {
		observation.Activity.ProviderID = binding.ProviderID
		observation.Activity.PromptID = turn
		observation.Activity.SourceDigest = digest
		observation.Activity.PendingTools = len(observation.Tools)
		if observation.Report != nil {
			observation.Activity.ClassifierTool = observation.Report.Tool
			observation.Activity.ConsecutiveClassifierErrors = observation.ClassifierErrors[observation.Report.Tool]
		}
		activity = &observation.Activity
	}
	return progress, observation.Report, activity
}
