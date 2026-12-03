package agentexecution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	execfixture "github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeCapabilityInputUsesOnlyCurrentPreparedMain(t *testing.T) {
	service, fixture := sessionFixture(t)
	pane, err := service.paneBinding(fixture.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	binding := pane
	binding.ProviderID = "29afdc4d-06db-4c6a-897c-3f761bec9cec"
	binding.ProviderHome = t.TempDir()
	binding.ProviderHomeProof = sessionDirectoryProof(binding.ProviderHome)
	processes, scope, _, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		t.Fatal(err)
	}
	binding.Scope = scope
	binding.Processes = map[int]string{binding.PID: processes[binding.PID].Token}
	origin := Spec{Key: "prepared-main", Persistent: true, Executor: "claude", Model: "free"}
	spec := Spec{Key: "project-main:turn:prompt", Persistent: true, Executor: "claude", SessionID: binding.ID, PreparedFrom: origin.Key, Prompt: "Read the frozen draft."}
	workspace := &Workspace{ID: "workspace", Directory: binding.Directory}
	receipt := Receipt{Session: binding.ID, State: "running", Workspace: workspace, Binding: &binding}
	dir, _ := service.directory(spec.Key)
	originDir, _ := service.directory(origin.Key)
	for _, path := range []string{dir, originDir, filepath.Join(binding.ProviderHome, "projects", "workspace")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	statePath, err := service.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	prompt := execrecord.SessionPrompt(dir, spec)
	state := execrecord.Lifecycle{
		State: "busy", Executor: "claude", Model: origin.Model, TurnID: "current-turn", PromptHash: execrecord.Hash(prompt), LaunchKey: spec.Key, Binding: binding,
	}
	stopped := true
	for path, data := range map[string]any{
		statePath: state, filepath.Join(dir, "spec.json"): spec, filepath.Join(dir, "receipt.json"): receipt,
		filepath.Join(originDir, "spec.json"): origin, filepath.Join(originDir, "receipt.json"): receipt,
		filepath.Join(originDir, "result.json"): Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped},
	} {
		if err := journal.Write(path, data); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(binding.ProviderHome, "projects", "workspace", binding.ProviderID+".jsonl")
	transcript, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = transcript.Close() })
	historicalRecord := "{\"type\":\"attachment\",\"payload\":\"" + strings.Repeat("x", 1<<20) + "\"}\n"
	for range 65 {
		if _, err := transcript.WriteString(historicalRecord); err != nil {
			t.Fatal(err)
		}
	}
	enc := json.NewEncoder(transcript)
	records, _, _ := execfixture.ClaudeReviewFixture(binding)
	records[1]["message"].(map[string]any)["content"] = prompt
	for _, record := range records {
		if err := enc.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	if err := transcript.Close(); err != nil {
		t.Fatal(err)
	}
	evidence, err := service.ClaudeCapabilityInput(spec.Key, execfixture.ClaudeEvidenceCapability, "approve")
	if err != nil || evidence == nil || len(evidence.Images) != 1 || len(evidence.Capabilities) != 1 {
		t.Fatalf("original active review unavailable: %+v %v", evidence, err)
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), Result{State: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	if evidence, err := service.ClaudeCapabilityInput(spec.Key, execfixture.ClaudeEvidenceCapability, "approve"); err == nil || evidence != nil {
		t.Fatalf("settled turn still exposed input: %+v %v", evidence, err)
	}
}
