package agent

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ybz21/Roami/internal/agent/mcode"
)

var mcodeModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+@-]{0,255}$`)
var launchWord = regexp.MustCompile(`^(?:'[^']*'|"[^"]*"|[^ \t\n\r;|&<>'"])+`)

// IsMCodeCommand recognizes a direct MCode launch in legacy command fields.
func IsMCodeCommand(command string) bool {
	for command = strings.TrimSpace(command); command != ""; command = strings.TrimSpace(command) {
		token := launchWord.FindString(command)
		if token == "" {
			return false
		}
		word := strings.NewReplacer("'", "", `"`, "").Replace(token)
		command = command[len(token):]
		if word == "--" || word == "exec" || word == "command" || filepath.Base(word) == "env" {
			continue
		}
		if name, _, assignment := strings.Cut(word, "="); assignment && name != "" && !strings.ContainsAny(name, "/ .") {
			continue
		}
		switch filepath.Base(word) {
		case "mcode", "minimax-code":
			return true
		default:
			return false
		}
	}
	return false
}

func MCodeInvocation(command string) (binary, model string, err error) {
	invalid := fmt.Errorf("LIFECYCLE_MCODE_INVALID_COMMAND")
	words := literalCommand(command)
	if len(words) == 0 || strings.ContainsAny(words[0], "\x00\r\n$\x60;|&<>") {
		return "", "", invalid
	}
	binary = words[0]
	if binary != "mcode" && (!filepath.IsAbs(binary) || filepath.Clean(binary) != binary || filepath.Base(binary) == ".") {
		return "", "", invalid
	}
	switch {
	case len(words) == 1:
		return binary, "", nil
	case len(words) == 2 && strings.HasPrefix(words[1], "--model="):
		model = strings.TrimPrefix(words[1], "--model=")
	case len(words) == 3 && (words[1] == "--model" || words[1] == "-m"):
		model = words[2]
	default:
		return "", "", invalid
	}
	if !mcodeModel.MatchString(model) {
		return "", "", invalid
	}
	return binary, model, nil
}

type mcodeAgent struct{}

func init() { Register(mcodeAgent{}) }

func (mcodeAgent) Kind() string             { return "mcode" }
func (mcodeAgent) DisplayName() string      { return "MiniMax Code" }
func (mcodeAgent) Bin() string              { return "mcode" }
func (mcodeAgent) PinsConversationID() bool { return false }
func (mcodeAgent) Descriptor() Descriptor {
	return Descriptor{Command: "mcode", SetupCommand: "mcode login", Interactive: true, CanInstall: true}
}

func (mcodeAgent) InteractiveArgs(opt StartOpts) []string {
	if opt.Model != "" {
		return []string{"--model", opt.Model}
	}
	return nil
}

func (mcodeAgent) OneShotArgs(opt StartOpts) []string {
	args := []string{"exec", "--input", "-"}
	if opt.Model != "" {
		args = append(args, "--model", opt.Model)
	}
	return args
}

func (mcodeAgent) ResumeCommand(id string) string {
	if !mcode.ValidConversationID(id) {
		return ""
	}
	return "mcode --session " + id
}

func (mcodeAgent) DetectConversationID(string) string { return "" }

func (mcodeAgent) ConversationDir(id string) string {
	home := mcode.DefaultHome()
	if home == "" {
		return ""
	}
	session, err := mcode.Lookup(home, id)
	if err != nil {
		return ""
	}
	return session.Directory
}
