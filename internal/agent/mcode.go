package agent

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ybz21/Roami/internal/agent/mcode"
)

var mcodeModel = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+@-]{0,255}$`)
var launchWord = regexp.MustCompile(`^(?:'[^']*'|"(?:[^"\\]|\\.)*"|\\.|[^ \t\n\r;|&<>'"\\])+`)
var launchWordPart = regexp.MustCompile(`'[^']*'|"(?:[^"\\]|\\.)*"|\\.|[^'"\\]+`)
var launchAssignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
var quotedLaunchEscape = strings.NewReplacer(`\"`, `"`, `\\`, `\`, `\$`, `$`, "\\`", "`")

// IsMCodeCommand recognizes a direct MCode launch in legacy command fields.
func IsMCodeCommand(command string) bool {
	for words := launchWords(strings.TrimSpace(command)); len(words) > 0; {
		word := words[0]
		words = words[1:]
		if launchAssignment.MatchString(word) {
			continue
		}
		switch name := filepath.Base(word); name {
		case "env":
			words = envCommand(words)
		case "exec", "command":
			words = shellBuiltinOperands(words, name)
		case "nohup":
			words = skipLaunchOptionDelimiter(words)
		case "mcode", "minimax-code":
			return true
		default:
			return false
		}
	}
	return false
}

func shellBuiltinOperands(words []string, builtin string) []string {
	for len(words) > 0 && len(words[0]) > 1 && words[0][0] == '-' {
		if words[0] == "--" {
			return words[1:]
		}
		options := words[0][1:]
		words = words[1:]
		for options != "" {
			flag := options[0]
			options = options[1:]
			if builtin == "command" {
				if flag != 'p' {
					return nil
				}
				continue
			}
			switch flag {
			case 'c', 'l':
			case 'a':
				if options == "" {
					if len(words) == 0 {
						return nil
					}
					words = words[1:]
				}
				options = ""
			default:
				return nil
			}
		}
	}
	return words
}

func skipLaunchOptionDelimiter(words []string) []string {
	if len(words) > 0 && words[0] == "--" {
		return words[1:]
	}
	return words
}

func launchWords(command string) []string {
	var words []string
	for command = strings.TrimLeft(command, " \t"); command != ""; command = strings.TrimLeft(command, " \t") {
		token := launchWord.FindString(command)
		if token == "" {
			break
		}
		var word strings.Builder
		for _, part := range launchWordPart.FindAllString(token, -1) {
			switch part[0] {
			case '\'':
				word.WriteString(part[1 : len(part)-1])
			case '"':
				word.WriteString(quotedLaunchEscape.Replace(part[1 : len(part)-1]))
			case '\\':
				word.WriteString(part[1:])
			default:
				word.WriteString(part)
			}
		}
		words = append(words, word.String())
		command = command[len(token):]
	}
	return words
}

func envCommand(words []string) []string {
	for len(words) > 0 {
		word := words[0]
		switch {
		case word == "--":
			return words[1:]
		case word == "-":
			words = words[1:]
		case strings.HasPrefix(word, "--"):
			option, value, attached := strings.Cut(word, "=")
			words = words[1:]
			switch option {
			case "--ignore-environment", "--null", "--debug", "--list-signal-handling":
				if attached {
					return nil
				}
			case "--block-signal", "--default-signal", "--ignore-signal":
			case "--unset", "--chdir", "--split-string":
				if !attached {
					if len(words) == 0 {
						return nil
					}
					value, words = words[0], words[1:]
				}
				if option == "--split-string" {
					words = append(launchWords(value), words...)
				}
			default:
				return nil
			}
		case strings.HasPrefix(word, "-"):
			words = words[1:]
			for options := word[1:]; options != ""; options = options[1:] {
				switch options[0] {
				case 'i', '0', 'v':
					continue
				case 'u', 'C', 'S':
					value := options[1:]
					if value == "" {
						if len(words) == 0 {
							return nil
						}
						value, words = words[0], words[1:]
					}
					if options[0] == 'S' {
						words = append(launchWords(value), words...)
					}
				default:
					return nil
				}
				break
			}
		default:
			return words
		}
	}
	return nil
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

func (mcodeAgent) Kind() string                   { return "mcode" }
func (mcodeAgent) DisplayName() string            { return "MiniMax Code" }
func (mcodeAgent) Bin() string                    { return "mcode" }
func (mcodeAgent) ModelConfiguration()            {}
func (mcodeAgent) PinsConversationID() bool       { return false }
func (mcodeAgent) InitialPromptDelimiter() string { return "--" }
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
