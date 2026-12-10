package agent

import (
	"context"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var antigravityModelFlag = regexp.MustCompile(`(?m)^[ \t]*--model(?:[ \t=]|$)`)

func AntigravitySupportsModel(ctx context.Context, binary string) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--help")
	cmd.WaitDelay = time.Second
	help, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState.ExitCode() != 1 {
		return false
	}
	return ctx.Err() == nil && antigravityModelFlag.Match(help)
}

// AntigravityInvocation recognizes literal agy command lines. Custom shell
// programs still run in the user’s shell.
func AntigravityInvocation(command string) (bin string, args []string, ok bool) {
	if runtime.GOOS == "windows" {
		return "", nil, false
	}
	words := literalCommand(command)
	if len(words) == 0 || filepath.Base(words[0]) != "agy" {
		return "", nil, false
	}
	return words[0], words[1:], true
}

func literalCommand(command string) []string {
	var words []string
	for command = strings.Trim(command, " \t"); command != ""; command = strings.Trim(command, " \t") {
		var word strings.Builder
		for len(command) > 0 && command[0] != ' ' && command[0] != '\t' {
			c := command[0]
			switch {
			case c == '\'' || c == '"':
				before, after, found := strings.Cut(command[1:], string(c))
				if !found || (c == '"' && strings.ContainsAny(before, "$`\\\n\r")) {
					return nil
				}
				word.WriteString(before)
				command = after
			case strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_./:=,+@%-", rune(c)):
				word.WriteByte(c)
				command = command[1:]
			default:
				return nil
			}
		}
		words = append(words, word.String())
	}
	return words
}

func AntigravityHasModelArg(args []string) bool {
	return antigravityHasFlag(args, "--model")
}

func AntigravityHasSettingsArg(args []string) bool {
	return antigravityHasFlag(args, "--settings")
}

func antigravityHasFlag(args []string, name string) bool {
	for _, arg := range args {
		switch {
		case arg == "--":
			return false
		case arg == name, strings.HasPrefix(arg, name+"="):
			return true
		}
	}
	return false
}
