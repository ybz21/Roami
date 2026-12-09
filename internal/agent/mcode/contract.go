package mcode

import (
	"regexp"
	"strings"
)

const DataDirEnv = "MINIMAX_DATA_DIR"

// The installed 0.8.7 TUI creates mvs_ session IDs and turn_ IDs at admission.
var sessionID = regexp.MustCompile(`^mvs_[0-9a-f]{32}$`)
var turnID = regexp.MustCompile(`^turn_[a-z0-9]{1,32}_[a-z0-9]{1,32}$`)

func ValidConversationID(id string) bool { return sessionID.MatchString(id) }
func ValidTurnID(id string) bool         { return turnID.MatchString(id) }

func profileArg(args []string) (name string, ok bool) {
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return name, true
		case arg == "--profile":
			i++
			if i == len(args) || !validProfile(args[i]) {
				return "", false
			}
			name = args[i]
		case strings.HasPrefix(arg, "--profile="):
			name = strings.TrimPrefix(arg, "--profile=")
			if !validProfile(name) {
				return "", false
			}
		case arg == "--session" || arg == "--project":
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		case arg == "-m" || arg == "--model" || arg == "--advisor" || arg == "--tui-mode" ||
			arg == "--system-prompt" || arg == "--system-prompt-file" ||
			arg == "--append-system-prompt" || arg == "--append-system-prompt-file":
			i++
		}
	}
	return name, true
}

func ResumeID(args []string) string {
	for i, arg := range args {
		switch {
		case arg == "--":
			return ""
		case arg == "--session" && i+1 < len(args) && ValidConversationID(args[i+1]):
			return args[i+1]
		case strings.HasPrefix(arg, "--session="):
			if id := strings.TrimPrefix(arg, "--session="); ValidConversationID(id) {
				return id
			}
		}
	}
	return ""
}
