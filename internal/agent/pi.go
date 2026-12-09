package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const maxPiHeaderBytes = 64 << 10

func init() { Register(pi{}) }

type pi struct{}

var piConversationIDPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,126}[A-Za-z0-9])?$`)

func (pi) Kind() string             { return "pi" }
func (pi) DisplayName() string      { return "Pi" }
func (pi) Bin() string              { return "pi" }
func (pi) PinsConversationID() bool { return true }
func (pi) OneShotPromptArg() bool   { return true }
func (pi) InteractiveArgs(opt StartOpts) []string {
	var args []string
	if opt.Model != "" {
		args = append(args, "--model", opt.Model)
	}
	if opt.ConvID != "" {
		args = append(args, "--session-id", opt.ConvID)
	}
	return args
}
func (pi) OneShotArgs(opt StartOpts) []string {
	return append([]string{"--print"}, pi{}.InteractiveArgs(opt)...)
}
func (pi) ResumeCommand(id string) string {
	if strings.TrimSpace(id) == "" {
		return ""
	}
	return "pi --session " + id
}
func (pi) DetectConversationID(string) string { return "" }

func piSessionsRoot() string {
	if dir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); dir != "" {
		return filepath.Join(dir, "sessions")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".pi", "agent", "sessions")
}

// ConversationDir reads the session header cwd when convID uniquely matches one Pi session file.
func (pi) ConversationDir(convID string) string {
	if !piConversationIDPattern.MatchString(convID) || strings.Contains(convID, "..") {
		return ""
	}
	root := piSessionsRoot()
	if root == "" {
		return ""
	}
	suffix := "_" + convID + ".jsonl"
	found := ""
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), suffix) {
			return nil
		}
		if found != "" {
			found = ""
			return fs.SkipAll
		}
		found = path
		return nil
	})
	if found == "" {
		return ""
	}
	f, err := os.Open(found)
	if err != nil {
		return ""
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxPiHeaderBytes+1))
	if err != nil || len(buf) == 0 {
		return ""
	}
	if nl := bytes.IndexByte(buf, '\n'); nl >= 0 {
		buf = buf[:nl]
	} else if len(buf) > maxPiHeaderBytes {
		return ""
	}
	var header struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Cwd  string `json:"cwd"`
	}
	if json.Unmarshal(buf, &header) != nil || header.Type != "session" || header.ID != convID {
		return ""
	}
	return header.Cwd
}

func (pi) InstallPackage() Package {
	return Package{Name: "@earendil-works/pi-coding-agent", IgnoreScripts: true}
}
func (pi) ModelConfiguration() {}
