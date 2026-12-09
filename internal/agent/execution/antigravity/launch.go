package antigravity

import (
	"encoding/json"
	"io"
	"strings"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func Args(spec record.Spec, provider string) []string {
	args := agent.AntigravityOptions(agent.StartOpts{Model: spec.Model, Permission: spec.Permission})
	if agent.AntigravityUseAPIKey() {
		args = append(args, "--settings", agent.AntigravityAPIKeySettings)
	}
	args = append(args, "--input-format", "stream-json",
		"--output-format", "stream-json", "--disable-slash-commands")
	if provider != "" {
		args = append(args, "--conversation", provider)
	}
	return args
}

func Input(text string) io.Reader {
	prompt, _ := json.Marshal(text)
	return strings.NewReader(`{"event":"user","message":{"content":` + string(prompt) + "}}\n")
}
