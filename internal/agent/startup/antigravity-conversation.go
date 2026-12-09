package agentstartup

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/agent"
)

const (
	antigravityLogSuffix     = ".conversation.pipe"
	antigravityBindingSuffix = ".conversation.json"
)

type AntigravityConversation struct {
	Process    string `json:"process"`
	Observer   string `json:"observer"`
	Home       string `json:"home"`
	ID         string `json:"id"`
	Generation uint64 `json:"generation"`
}

// AntigravityResolveOptions carries optional host-verified lifecycle bindings
// used when an Antigravity process was not launched through the --log-file relay.
type AntigravityResolveOptions struct {
	Managed       bool
	ManagedFailed bool
	ManagedID     string
}

type antigravityDiscoveryState int

const (
	antigravityDiscoveryResolved antigravityDiscoveryState = iota
	antigravityDiscoveryAmbiguous
	antigravityDiscoveryUnknown
)

type antigravityParsedArgs struct {
	interactive   bool
	resumeID      string
	resumeInvalid bool
}

func isAntigravitySubcommand(arg string) bool {
	switch arg {
	case "acp", "agent", "agents", "changelog", "conversations", "help",
		"install", "mcp", "mic-serve", "models", "plugin", "plugins",
		"remote-control", "update", "usage":
		return true
	}
	return false
}

// parseAntigravityArgs inspects agy's argv without letting prompt text spoof flags.
func parseAntigravityArgs(args []string) antigravityParsedArgs {
	if len(args) == 0 || filepath.Base(args[0]) != "agy" {
		return antigravityParsedArgs{}
	}
	parsed := antigravityParsedArgs{interactive: true}
	seenPositional := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			if !seenPositional {
				seenPositional = true
				if isAntigravitySubcommand(arg) {
					parsed.interactive = false
				}
			}
			continue
		}
		name, value, hasEq := strings.Cut(arg, "=")
		flag := strings.TrimPrefix(strings.TrimPrefix(name, "-"), "-")
		switch flag {
		case "h", "help", "version":
			parsed.interactive = false
		case "p", "print", "prompt", "input-format", "output-format", "print-timeout", "json-schema":
			parsed.interactive = false
			if !hasEq && i+1 < len(args) {
				i++
			}
		case "conversation", "conversation-id", "resume", "r":
			if !hasEq {
				if i+1 >= len(args) {
					parsed.resumeInvalid = true
					continue
				}
				i++
				value = args[i]
			}
			if !agent.ValidAntigravityConversationID(value) {
				parsed.resumeInvalid = true
				parsed.resumeID = ""
				continue
			}
			if parsed.resumeID != "" && parsed.resumeID != value {
				parsed.resumeInvalid = true
				parsed.resumeID = ""
				continue
			}
			if !parsed.resumeInvalid {
				parsed.resumeID = value
			}
		case "add-dir", "agent", "effort", "i", "prompt-interactive", "log-file", "mode", "model", "project", "settings":
			if !hasEq && i+1 < len(args) {
				i++
			}
		}
	}
	return parsed
}

type AntigravityTranscriptFile struct {
	*os.File
	Device, Inode uint64
}

func validAntigravityAttemptName(name string) bool {
	_, err := hex.DecodeString(name)
	return len(name) == 32 && err == nil
}

// antigravityVersionSupportsLogFile accepts Antigravity CLI >= 1.5.18 so automatic CLI updates
// (e.g. 1.5.20 -> 1.5.27 -> 1.6.x) keep conversation transcript binding working.
func antigravityVersionSupportsLogFile(raw string) bool {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	if idx := strings.IndexAny(s, " \t\r\n-+"); idx >= 0 {
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 3 {
		return false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	patch, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || major < 0 || minor < 0 || patch < 0 {
		return false
	}
	if major != 1 {
		return major > 1
	}
	if minor != 5 {
		return minor > 5
	}
	return patch >= 18
}

var antigravityLogLine = regexp.MustCompile(`^I[0-9]{4} [0-9:.]+ +[0-9]+ ([a-z_]+[.]go):[0-9]+\] (.*)$`)

type antigravityStream struct {
	active, candidate string
}

func (s *antigravityStream) observe(line string) {
	match := antigravityLogLine.FindStringSubmatch(line)
	if match == nil {
		return
	}
	source, message := match[1], match[2]
	switch source {
	case "conversation_manager.go":
		if message == "Stopping conversation stream" {
			s.active, s.candidate = "", ""
		} else if id, ok := antigravityLogUUID(message, "Streaming conversation "); ok {
			s.active, s.candidate = "", id
		}
	case "server.go":
		if id, ok := antigravityLogUUID(message, "Starting conversation update stream for "); ok && id == s.candidate {
			s.active = id
			s.candidate = ""
		} else if id, ok := antigravityLogUUID(strings.TrimSuffix(message, ", sending completion signal"), "Stream goroutine exited for "); ok && id == s.active {
			s.active = ""
		}
	}
}

func antigravityLogUUID(message, prefix string) (string, bool) {
	if len(message) != len(prefix)+36 || message[:len(prefix)] != prefix {
		return "", false
	}
	id := message[len(prefix):]
	return id, agent.ValidAntigravityConversationID(id)
}

func observeAntigravityStream(scanner *bufio.Scanner, connected func(), publish func(string) bool) {
	scanner.Buffer(make([]byte, 4096), 256<<10)
	var stream antigravityStream
	for scanner.Scan() {
		if connected != nil {
			connected()
			connected = nil
		}
		previous := stream.active
		stream.observe(scanner.Text())
		if previous != stream.active && !publish(stream.active) {
			return
		}
	}
	// An interrupted log cannot attest to the currently open conversation.
	publish("")
}

func writeAntigravityConversation(path string, binding AntigravityConversation) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agy-conversation-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	writeErr := json.NewEncoder(tmp).Encode(binding)
	if closeErr := tmp.Close(); closeErr != nil {
		return closeErr
	}
	if writeErr != nil {
		return writeErr
	}
	return os.Rename(tmp.Name(), path)
}
