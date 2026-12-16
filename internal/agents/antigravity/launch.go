package antigravity

import (
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

const APIKeySettings = `{"modelProvider":"gemini"}`

func useAPIKey() bool {
	return strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != ""
}

func optionArgs(model, permission string) []string {
	var args []string
	if model != "" {
		args = append(args, "--model", model)
	}
	switch permission {
	case "auto":
		args = append(args, "--mode", "accept-edits")
	case "dangerously-skip-permissions":
		args = append(args, "--dangerously-skip-permissions")
	case "plan":
		args = append(args, "--mode", "plan")
	}
	return args
}

func Args(spec record.Spec, provider string) []string {
	args := optionArgs(spec.Model, spec.Permission)
	if useAPIKey() {
		args = append(args, "--settings", APIKeySettings)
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
