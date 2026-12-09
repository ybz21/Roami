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
