package agentexecution

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/agents/claude"
	"github.com/ybz21/Roami/internal/modelgateway/httpapi"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

func TestClaudeObservedModelCheckpointKeepsLargeBoundHistory(t *testing.T) {
	_, binding, _, transcript, _ := rejectedClaudeTask(t)
	binding.ProviderHome = filepath.Dir(filepath.Dir(filepath.Dir(transcript)))
	state := execrecord.Lifecycle{Binding: binding, TurnID: "original", PromptHash: execrecord.Hash("original request")}
	result := Result{Summary: "Ready", FinishedMS: time.Date(2026, 11, 30, 12, 0, 1, 0, time.UTC).UnixMilli()}
	line := func(recordType, turn, text string, meta bool) map[string]any {
		return map[string]any{"type": recordType, "sessionId": binding.ProviderID, "cwd": binding.Directory,
			"promptId": turn, "timestamp": "2026-11-30T12:00:00Z", "isMeta": meta, "message": map[string]string{"content": text}}
	}
	original := line("user", state.TurnID, "original request", false)
	assistant := line("assistant", state.TurnID, "Ready", false)
	const picker = "picker"
	receipt := line("user", picker, "<local-command-stdout>Set model to `workbuddy` and saved as your default for new sessions</local-command-stdout>", false)
	records := []map[string]any{
		original, assistant, line("user", picker, claude.ClaudeLocalCommandCaveat, true),
		line("user", picker, "<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args></command-args>", false), receipt,
	}
	var payload bytes.Buffer
	for _, record := range records {
		if err := json.NewEncoder(&payload).Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	if suffix, found := claude.ClaudeBoundModelSuffix(payload.Bytes(), state, result, "workbuddy"); !found || len(suffix) != payload.Len() {
		t.Fatal("bound model receipt was rejected")
	}
	if suffix, found := claude.ClaudeBoundModelSuffix(payload.Bytes(), state, result, "free"); !found || suffix != nil {
		t.Fatal("a different model was treated as the recorded model")
	}
	file, err := os.OpenFile(transcript, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Seek(98<<20, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(append([]byte("\n"), payload.Bytes()...)); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	anchor, digest, ok := claude.ClaudeObservedModelCheckpoint(state, result, "workbuddy")
	if !ok || len(digest) != 64 || anchor.Offset <= 64<<20 {
		t.Fatalf("large transcript did not retain the original model proof: %v", ok)
	}
	if current, ok := claude.ClaudeModelCheckpoint(binding); !ok || current != anchor {
		t.Fatal("the picker discarded the append anchor for a large history")
	}
	later, err := json.Marshal(line("user", "next", "actual later input", false))
	if err != nil {
		t.Fatal(err)
	}
	file, err = os.OpenFile(transcript, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write(append(later, '\n')); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	if data := claude.ClaudeModelAppend(binding, anchor); !bytes.Equal(data, append(later, '\n')) {
		t.Fatal("large transcript checkpoint did not isolate the newly appended record")
	}
	if _, _, ok = claude.ClaudeObservedModelCheckpoint(state, result, "workbuddy"); ok {
		t.Fatal("model repair accepted later conversation work")
	}
}

func TestSelectClaudeModelRepairsDriftWithinOriginalSession(t *testing.T) {
	s, binding, _, trace, _ := rejectedClaudeTask(t)
	binding.ProviderHome = filepath.Dir(filepath.Dir(filepath.Dir(trace)))
	binding.ProviderHomeProof = sessionDirectoryProof(binding.ProviderHome)
	const route = "configured-free"
	const original = "prepared-model-repair"
	const gateway = "http://127.0.0.1:19147"
	origin, _ := s.directory(original)
	if err := os.MkdirAll(origin, 0700); err != nil {
		t.Fatal(err)
	}
	initial := Spec{Key: original, Executor: "claude", Model: route, Persistent: true, Prompt: "Start the existing session"}
	stopped := true
	result := Result{State: "succeeded", InputStopped: &stopped, OutcomeKnown: &stopped, Summary: "Ready", FinishedMS: time.Now().UnixMilli()}
	receipt := Receipt{Session: binding.ID, Binding: &binding, Workspace: &Workspace{Directory: binding.Directory}}
	for name, value := range map[string]any{"spec.json": initial, "receipt.json": receipt, "result.json": result} {
		if err := journal.Write(filepath.Join(origin, name), value); err != nil {
			t.Fatal(err)
		}
	}
	statePath, err := s.lifecycleFile(binding)
	if err != nil {
		t.Fatal(err)
	}
	state := execrecord.Lifecycle{Executor: "claude", Binding: binding, Model: route, State: "unknown",
		TurnID: "original-prompt", CompletedKey: original, PromptHash: execrecord.Hash(execrecord.SessionPrompt(origin, initial))}
	if err = journal.Write(statePath, state); err != nil {
		t.Fatal(err)
	}
	record := func(kind, prompt, content string, meta bool) map[string]any {
		return map[string]any{"type": kind, "promptId": prompt, "sessionId": binding.ProviderID, "cwd": binding.Directory,
			"timestamp": time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano),
			"isMeta":    meta, "message": map[string]string{"content": content}}
	}
	picker := func(id, output string) []map[string]any {
		return []map[string]any{record("user", id, claude.ClaudeLocalCommandCaveat, true),
			record("user", id, "<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args></command-args>", false),
			record("user", id, output, false)}
	}
	records := []map[string]any{record("user", state.TurnID, execrecord.SessionPrompt(origin, initial), false), record("assistant", state.TurnID, result.Summary, false)}
	records = append(records, picker("external", "<local-command-stdout>Set model to `workbuddy` and saved as your default for new sessions</local-command-stdout>")...)
	fixture.WriteReportRecords(t, trace, records)
	appendPath := filepath.Join(s.Runtime.DataDir, "session-only-proof")
	fixture.WriteReportRecords(t, appendPath, picker("repair", "<local-command-stdout>Set model to `Free project route` for this session only</local-command-stdout>"))

	profile := filepath.Join(binding.ProviderHome, "settings.json")
	settings := []byte(`{"env":{"ANTHROPIC_BASE_URL":"` + gateway + `"}}`)
	if err = os.WriteFile(profile, settings, 0600); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve(s.Runtime.HomeDir, s.Runtime.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	socket := httpapi.Socket(paths.Socket)
	if err = os.MkdirAll(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data := map[string]any{"revision": "fixture"}
		switch r.URL.Path {
		case "/v1/model-gateway/models":
			if r.URL.Query().Get("free") != "true" {
				t.Error("repair did not ask for free-only admission")
			}
			data["models"] = []map[string]any{{"id": route, "configured": true, "enabled": true, "pricing": "confirmed-free"}}
		case "/v1/model-gateway/catalog":
			data["baseUrl"] = gateway
			data["models"] = []map[string]string{{"id": route, "name": "Free project route"}}
		default:
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	})}
	t.Cleanup(func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()

	root := s.Runtime.DataDir
	stub := stubOf(s)
	stub.mu.Lock()
	stub.screenFile = filepath.Join(root, "repair-screen")
	stub.promptFile = filepath.Join(root, "repair-paste")
	stub.onSubmit = func(_ sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error, bool) {
		_ = os.WriteFile(filepath.Join(root, "repair-paste"), []byte(req.Payload), 0600)
		return sessionbackend.SubmitReceipt{RequestID: req.RequestID, Accepted: true}, nil, true
	}
	stub.onWriteInput = func(_ sessionbackend.Target, data []byte) (error, bool) {
		var key string
		switch string(data) {
		case "\r":
			key = "Enter"
		case "\x1b[B":
			key = "Down"
		case "s":
			key = "s"
		default:
			return fmt.Errorf("unexpected key %q", data), true
		}
		if f, err := os.OpenFile(filepath.Join(root, "repair-keys"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
			_, _ = fmt.Fprintf(f, "%s\n", key)
			_ = f.Close()
		}
		switch key {
		case "Enter", "Down":
			footer := "↓ to navigate · Enter to save · Esc to cancel"
			if key == "Down" {
				footer = "↑/↓ to navigate · s to use this session only · / to search · Enter to save · Esc to cancel"
			}
			screen := "Select model\nYour pick is the default for new sessions. For other models, use --model.\n❯ 1. Free project route From gateway\n" + footer + "\n"
			_ = os.WriteFile(filepath.Join(root, "repair-screen"), []byte(screen), 0600)
		case "s":
			if proof, err := os.ReadFile(filepath.Join(root, "session-only-proof")); err == nil {
				if f, err := os.OpenFile(trace, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
					_, _ = f.Write(proof)
					_ = f.Close()
				}
			}
			_ = os.WriteFile(filepath.Join(root, "repair-screen"), []byte("Set model to Free project route for this session only\n────\n❯\n────\n"), 0600)
		}
		return nil, true
	}
	stub.mu.Unlock()
	spec := ModelSelectionSpec{Key: "repair-same-route", PreparedFrom: original, ExpectedModel: route, Model: route, ObservedNativeModel: "workbuddy"}
	pane, err := s.paneBinding(binding.ID, false)
	if err != nil || !claude.ClaudeModelSelectionReady(pane, state, spec) {
		t.Fatalf("fixture does not attest an idle pane: %v, directory match=%t host match=%t provider home=%t process=%t stopped=%t",
			err, pane.DirectoryProof == binding.DirectoryProof, pane.HostProof == binding.HostProof, binding.ProviderHomeProof != "",
			claude.ClaudeCapabilityProcess(binding), process.Stopped(binding))
	}
	if err = s.preparedContinuation(Spec{SessionID: binding.ID, PreparedFrom: original, Executor: "claude"}, state); err != nil {
		t.Fatalf("fixture does not attest the original execution: %v", err)
	}
	if _, ok := s.claude().ClaudeCompletedModelRun(state); !ok {
		t.Fatal("fixture does not attest the last managed stop")
	}
	if _, err = s.PreparedSession(original); err == nil {
		t.Fatal("an unrelated model was accepted for ordinary continuation")
	}
	wrong := spec
	wrong.ObservedNativeModel = "unrelated"
	if _, err = s.SelectClaudeModel(context.Background(), wrong); err == nil {
		t.Fatal("repair accepted a different observed model")
	}
	if _, err = s.ObserveClaudeModel(context.Background(), spec); err == nil {
		t.Fatal("observation invented a repair before the picker ran")
	}
	if _, err = os.Stat(filepath.Join(s.Runtime.DataDir, "repair-keys")); !os.IsNotExist(err) {
		t.Fatalf("unproven repair touched the terminal: %v", err)
	}
	anchor, ok := claude.ClaudeModelCheckpoint(binding)
	if !ok {
		t.Fatal("fixture does not attest the transcript before model selection")
	}
	got, err := s.SelectClaudeModel(context.Background(), spec)
	if err != nil || got.SessionID != binding.ID || got.ProviderID != binding.ProviderID || got.Model != route {
		t.Fatalf("repair did not preserve the original identity: %+v %v", got, err)
	}
	selectionDir, err := s.directory("model-selection:" + spec.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(selectionDir, "receipt.json")); err != nil {
		t.Fatal(err)
	}
	replayed, err := s.ObserveClaudeModel(context.Background(), spec)
	if err != nil || replayed != got {
		t.Fatalf("observation did not recover the lifecycle receipt: %+v %v", replayed, err)
	}
	if selected, err := s.SelectClaudeModel(context.Background(), spec); err != nil || selected != got {
		t.Fatalf("replayed repair changed its receipt: %+v %v", selected, err)
	}
	if err = os.Remove(filepath.Join(selectionDir, "receipt.json")); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(settings)
	reserved := state
	reserved.ModelSelection = &execrecord.ClaudeModelIntent{
		Spec: spec, Target: execrecord.ClaudePickerModel{Display: got.NativeDisplay, NativeID: got.NativeID},
		Anchor: anchor, SettingsHash: hex.EncodeToString(digest[:]), CompletedKey: state.CompletedKey, TurnID: state.TurnID,
	}
	if err = journal.Write(statePath, reserved); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.ObserveClaudeModel(context.Background(), spec)
	if err != nil || recovered.Proof != got.Proof || recovered.SessionID != got.SessionID {
		t.Fatalf("observation did not settle the reserved model selection: %+v %v", recovered, err)
	}
	keys, err := os.ReadFile(filepath.Join(s.Runtime.DataDir, "repair-keys"))
	if err != nil || string(keys) != "Enter\nDown\ns\n" {
		t.Fatalf("unexpected terminal control: %q %v", keys, err)
	}
	paste, err := os.ReadFile(filepath.Join(s.Runtime.DataDir, "repair-paste"))
	if err != nil || string(paste) != "/model" {
		t.Fatalf("repair submitted a conversation message: %q %v", paste, err)
	}
	current, err := os.ReadFile(profile)
	if err != nil || !bytes.Equal(settings, current) {
		t.Fatal("repair changed the saved model settings")
	}
	if err = journal.Read(statePath, &state); err != nil {
		t.Fatal(err)
	}
	state.State = "unknown"
	if err = journal.Write(statePath, state); err != nil {
		t.Fatal(err)
	}
	verified, err := s.PreparedSession(original)
	if err != nil || verified.SessionID != binding.ID || verified.ConfiguredModel != route {
		t.Fatalf("late idle notification lost the repaired binding: %+v %v", verified, err)
	}
	unsubmitted := ModelSelectionSpec{Key: "unsubmitted", PreparedFrom: original, ExpectedModel: route, Model: "never-selected"}
	if _, err = s.ObserveClaudeModel(context.Background(), unsubmitted); err == nil || err.Error() != "SESSION_MODEL_SELECTION_TARGET_UNCONFIRMED" {
		t.Fatalf("observation could not prove the unchanged binding: %v", err)
	}
	if _, err = s.SelectClaudeModel(context.Background(), unsubmitted); err == nil || err.Error() != "SESSION_MODEL_SELECTION_TARGET_UNCONFIRMED" {
		t.Fatalf("the delayed selection bypassed its native observation receipt: %v", err)
	}
	lastKeys, err := os.ReadFile(filepath.Join(s.Runtime.DataDir, "repair-keys"))
	if err != nil || !bytes.Equal(lastKeys, keys) {
		t.Fatalf("observation replay operated the terminal: %q %v", lastKeys, err)
	}

}
