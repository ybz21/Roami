package structured

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/antigravity"
	"github.com/ybz21/Roami/internal/agent/execution/opencode"
	execoutput "github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/pi"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/procctl"
)

func Args(spec record.Spec, provider string) []string {
	switch spec.Executor {
	case "antigravity":
		return antigravity.Args(spec, provider)
	case "opencode":
		return opencode.Args(spec, provider)
	default:
		return pi.Args(spec, provider)
	}
}

func Run(ctx context.Context, dir string, spec record.Spec, receipt record.Receipt, provider string, stdout, stderr io.Writer) (record.Result, string) {
	if spec.PromptFormat == "markdown-session" {
		spec.Prompt = record.SessionPrompt(dir, spec)
	}
	result := record.Result{State: "failed", ExitCode: -1, Summary: "EXECUTOR_START_FAILED"}
	if spec.Executor == "antigravity" && !agent.AntigravityManagedConfigured() {
		result.Summary = "EXECUTOR_AUTH_REQUIRED"
		result.FinishedMS = time.Now().UnixMilli()
		return result, provider
	}
	if spec.Executor == "antigravity" && provider != "" && !agent.ValidAntigravityConversationID(provider) {
		result.Summary = "INVALID_EXECUTOR_EVENT_STREAM"
		result.FinishedMS = time.Now().UnixMilli()
		return result, ""
	}
	if provider == "" && spec.Executor == "pi" {
		provider = uuid.NewString()
	}
	parsed := newOutput(spec.Executor, provider)
	output, diagnostics := &execoutput.Tail{Limit: 32000}, &execoutput.Tail{Limit: 8000}
	bin, err := agent.ResolveBinary(spec.Executor)
	if err != nil {
		result.Summary = "EXECUTOR_BINARY_UNAVAILABLE"
		result.FinishedMS = time.Now().UnixMilli()
		return result, provider
	}
	runCtx, cancel := process.Context(ctx, receipt.DeadlineMS)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, Args(spec, provider)...)
	cmd.Dir = receipt.Workspace.Directory
	cmd.Env = gitcontext.ForDirectory(os.Environ())
	if spec.Executor == "opencode" {
		cmd.Stdin = strings.NewReader(spec.Prompt)
	}
	if spec.Executor == "antigravity" {
		cmd.Stdin = antigravity.Input(spec.Prompt)
	}
	procctl.SetProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return procctl.KillGroupErr(cmd.Process.Pid, true)
	}
	cmd.WaitDelay = 2 * time.Second
	// Keep structured evidence separate from the human handoff.
	cmd.Stdout = io.MultiWriter(stdout, output, parsed)
	cmd.Stderr = io.MultiWriter(stderr, diagnostics)
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-runCtx.Done():
				return
			case <-ticker.C:
				if _, e := os.Stat(filepath.Join(dir, "cancel.json")); e == nil {
					cancel()
					return
				}
			}
		}
	}()
	if _, e := os.Stat(filepath.Join(dir, "cancel.json")); e == nil {
		cancel()
	}
	started := time.Now().UnixMilli()
	err = cmd.Run()
	close(done)
	if cmd.Process != nil {
		procctl.SignalGroup(cmd.Process.Pid, true)
	}
	parsed.Finish()
	result.Stderr = diagnostics.String()
	result.Output = output.String()
	result.FinishedMS = time.Now().UnixMilli()
	result.Summary = strings.TrimSpace(parsed.Text.String())
	if err == nil && spec.Executor == "opencode" && !parsed.Invalid && !parsed.Failed && parsed.Provider != "" {
		var answer string
		answer, err = opencode.ExportResult(runCtx, bin, parsed.Provider, cmd.Dir, spec.Prompt, started)
		if err == nil {
			result.Summary = answer
			parsed.Complete = true
		}
	} else if err == nil {
		err = parsed.Validate()
	}
	if err == nil {
		result.State = "succeeded"
		result.ExitCode = 0
	} else {
		if exit, ok := err.(*exec.ExitError); ok {
			result.ExitCode = exit.ExitCode()
		}
		if result.Summary == "" {
			result.Summary = "EXECUTOR_FAILED"
		}
		if _, ok := err.(*exec.ExitError); !ok {
			result.Summary = err.Error()
		}
	}
	if runCtx.Err() != nil {
		result.State = "failed"
		result.Summary = process.InterruptionCode(runCtx)
		if _, e := os.Stat(filepath.Join(dir, "cancel.json")); e == nil {
			result.State = "cancelled"
			result.Summary = "Execution cancelled"
		}
	}
	if parsed.Invalid {
		return result, ""
	}
	return result, parsed.Provider
}
