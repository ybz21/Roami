package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/modelgateway/catalog"
)

func TestClaudePickerRecognizesOnlyTheNativeRouteRetryHint(t *testing.T) {
	const errorLine = `API Error: 503 {"error":{"code":"MODEL_ROUTE_NO_AVAILABLE_MEMBER"}}` + "\n"
	frame := func(text string) string { return "──────\n❯ " + text + "\n──────\n" }
	hint := "\x1b[2m" + claudePickerRetryHint + "\x1b[22m"
	for _, tc := range []struct {
		name, screen string
		want         bool
	}{
		{"dimmed native hint", errorLine + frame(hint), true},
		{"reset then dim", errorLine + frame(strings.Replace(hint, "[2m", "[0;2m", 1)), true},
		{"literal draft", errorLine + frame(claudePickerRetryHint), false},
		{"palette index is not dim", errorLine + frame("\x1b[38;5;2m"+claudePickerRetryHint), false},
		{"style resets before text", errorLine + frame("\x1b[2m\x1b[22m"+claudePickerRetryHint), false},
		{"foreign error", "API Error: 403\n" + frame(hint), false},
		{"hint from older frame", errorLine + frame(hint) + frame("draft"), false},
		{"draft outside the prior frame", errorLine + frame(hint) + "❯ draft", false},
		{"hint combined with draft", errorLine + frame(hint+" draft"), false},
		{"unframed log text", errorLine + "❯ " + hint, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := claudeRouteRetryPrompt(tc.screen); got != tc.want {
				t.Fatalf("retry hint accepted = %v, want %v", got, tc.want)
			}
		})
	}
	if !claudeEmptyPrompt(frame("")) || claudeEmptyPrompt(frame("")+frame("pending text")) {
		t.Fatal("the empty prompt check did not use the latest frame")
	}
}

func TestClaudeRetryHintRequiresTheExactPickerInputBeforeSubmit(t *testing.T) {
	frame := func(text string) string { return "──────\n❯ " + text + "\n──────\n" }
	shown := []string{frame(claudePickerRetryHint), frame("/model")}
	if !claudePickerInputReady(context.Background(), func() (string, error) {
		screen := shown[0]
		shown = shown[1:]
		return screen, nil
	}) {
		t.Fatal("picker was not ready after the verified redraw")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, input := range []string{"/model " + claudePickerRetryHint, "/model", "draft/model"} {
		if claudePickerInputReady(ctx, func() (string, error) { return frame(input), nil }) {
			t.Fatalf("accepted unverified input %q", input)
		}
	}
}

func TestClaudePickerCanSettleAnUnchangedModel(t *testing.T) {
	binding := execrecord.SessionBinding{ProviderID: fixture.CompletionThread, Directory: t.TempDir()}
	const commandID = "11111111-1111-4111-8111-111111111111"
	const resultID = "22222222-2222-4222-8222-222222222222"
	command := map[string]any{
		"type": "system", "subtype": "local_command", "level": "info", "sessionId": binding.ProviderID,
		"cwd": binding.Directory, "uuid": commandID,
		"content": "<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args></command-args>",
	}
	result := map[string]any{
		"type": "system", "subtype": "local_command", "level": "info", "sessionId": binding.ProviderID,
		"cwd": binding.Directory, "uuid": resultID, "parentUuid": commandID,
		"content":    "<local-command-stdout>Kept model as `free`</local-command-stdout>",
		"commandRun": map[string]string{"command": "model", "args": ""},
	}
	first, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	second, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	data := string(first) + "\n" + string(second) + "\n"
	if id, ok := claudeUnchangedModelProof([]byte(data), binding, "free"); id != commandID || !ok {
		t.Fatal("original model was not confirmed")
	}
	annotations := `{"type":"last-prompt","sessionId":"` + binding.ProviderID + `","leafUuid":"` + resultID + `"}` + "\n" +
		`{"type":"cost-state","sessionId":"` + binding.ProviderID + `"}` + "\n"
	const display = "团队本机 Qwen 4B"
	const nativeID = "roami-claude/teamqwenlocal/roami-team-local-qwen"
	for _, label := range []string{display, nativeID} {
		transcript := strings.Replace(data, "`free`", "`"+label+"`", 1) + annotations
		if id, ok := claudeUnchangedModelProof([]byte(transcript), binding, "free", display, nativeID); id != commandID || !ok {
			t.Fatalf("native unchanged receipt was not confirmed for %q", label)
		}
	}
	for _, modified := range []string{
		strings.Replace(data, `"parentUuid":"`+commandID+`"`, `"parentUuid":"`+resultID+`"`, 1),
		strings.Replace(data, "Kept model as", "Set model to", 1),
		strings.Replace(data, "`free`", "`other`", 1),
		strings.Replace(data, `"args":""`, `"args":"free"`, 1),
		strings.Replace(data, binding.ProviderID, resultID, 1),
		data + `{"type":"api-request"}` + "\n",
		data + strings.Replace(annotations, binding.ProviderID, resultID, 1),
		data + strings.Replace(annotations, resultID, commandID, 1),
		data + annotations + data,
	} {
		if _, ok := claudeUnchangedModelProof([]byte(modified), binding, "free"); ok {
			t.Fatalf("unbound unchanged receipt accepted: %s", modified)
		}
	}
	statePath := filepath.Join(t.TempDir(), "state.json")
	spec := execrecord.ModelSelectionSpec{Key: "test", ExpectedModel: "free", Model: "another"}
	state := execrecord.Lifecycle{Binding: binding, Model: "free", ModelSelection: &execrecord.ClaudeModelIntent{Spec: spec}}
	if err := clearUnchangedModelSelection(statePath, state, spec); !errors.Is(err, claudePickerTargetUnconfirmed) {
		t.Fatal(err)
	}
	var saved execrecord.Lifecycle
	if err := journal.Read(statePath, &saved); err != nil || saved.ModelSelection != nil || saved.ConfiguredModel() != "free" {
		t.Fatalf("unchanged result did not release only its own request: %v", err)
	}
}

func TestClaudeSessionModelProofOnlyAcceptsBoundLocalSelection(t *testing.T) {
	base := t.TempDir()
	binding := execrecord.SessionBinding{ProviderID: fixture.CompletionThread, ProviderHome: t.TempDir(), Directory: filepath.Join(base, "fixture")}
	subdirectory := filepath.Join(binding.Directory, "materials", "snapshot")
	sibling := filepath.Join(base, "fixture-other")
	for _, path := range []string{subdirectory, sibling} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	escape := filepath.Join(binding.Directory, "escape")
	if err := os.Symlink(sibling, escape); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(binding.ProviderHome, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(dir, binding.ProviderID+".jsonl")
	before := []byte(strings.Repeat("{\"type\":\"cost-state\"}\n", 1000))
	if err := os.WriteFile(transcript, before, 0600); err != nil {
		t.Fatal(err)
	}
	anchor, ok := ClaudeModelCheckpoint(binding)
	if !ok {
		t.Fatal("initial transcript was not anchored")
	}
	const model = "openrouter/free"
	const command = "<command-name>/model</command-name>\n  <command-message>model</command-message>\n  <command-args></command-args>"
	const selected = "<local-command-stdout>Set model to `" + model + "` for this session only</local-command-stdout>"
	record := func(prompt, content string, meta bool) string {
		t.Helper()
		data, err := json.Marshal(map[string]any{
			"type": "user", "sessionId": binding.ProviderID, "cwd": binding.Directory,
			"promptId": prompt, "isMeta": meta, "message": map[string]string{"content": content},
		})
		if err != nil {
			t.Fatal(err)
		}
		return string(data) + "\n"
	}
	prefix := record("picker", ClaudeLocalCommandCaveat, true) + record("picker", command, false)
	proof := prefix + record("picker", selected, false)
	atDirectory := func(data, directory string) string {
		from, _ := json.Marshal(binding.Directory)
		to, _ := json.Marshal(directory)
		return strings.ReplaceAll(data, string(from), string(to))
	}
	commandWithArgs := strings.Replace(command, "<command-args></command-args>", "<command-args>free</command-args>", 1)
	for _, tc := range []struct {
		name, suffix string
		accepted     bool
	}{
		{"valid scoped selection", proof, true},
		{"valid workspace subdirectory", atDirectory(proof, subdirectory), true},
		{"foreign sibling", atDirectory(proof, sibling), false},
		{"escaping symlink", atDirectory(proof, escape), false},
		{"relative directory", atDirectory(proof, "materials/snapshot"), false},
		{"missing directory", atDirectory(proof, ""), false},
		{"changed directory", atDirectory(prefix, subdirectory) + record("picker", selected, false), false},
		{"saved default", prefix + record("picker", strings.ReplaceAll(selected, "for this session only", "and saved as your default for new sessions"), false), false},
		{"other model", prefix + record("picker", strings.ReplaceAll(selected, "openrouter/free", "paid"), false), false},
		{"other prompt", prefix + record("another-prompt", selected, false), false},
		{"explicit model", record("picker", ClaudeLocalCommandCaveat, true) + record("picker", commandWithArgs, false) + record("picker", selected, false), false},
		{"next request", proof + "{\"type\":\"api-request\"}\n", false},
		{"repeated selection", proof + proof, false},
		{"partial record", strings.TrimSuffix(proof, "\n"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(transcript, append(append([]byte{}, before...), []byte(tc.suffix)...), 0600); err != nil {
				t.Fatal(err)
			}
			got, ok := claudeSessionModelProof(binding, anchor, []string{model})
			if ok != tc.accepted || tc.accepted && (got.PromptID != "picker" || len(got.Digest) != 64) {
				t.Fatalf("proof = %#v, %v, want accepted = %v", got, ok, tc.accepted)
			}
		})
	}
	if err := os.Rename(transcript, transcript+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, append(append([]byte{}, before...), []byte(proof)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := claudeSessionModelProof(binding, anchor, []string{model}); ok {
		t.Fatal("replacement accepted as the original transcript")
	}
}

func TestClaudePickerRequiresAnExactGatewayLabelAndSessionOnlyAction(t *testing.T) {
	gateway := claudeGatewayCatalog{
		Models:              []catalog.CatalogModel{{ID: "route", Name: "Free"}, {ID: "other", Name: "Free"}},
		QualifiedModelIDs:   map[string]string{"route": "source/openrouter/free"},
		PublishedModelIDs:   map[string]string{"route": "roami.gateway/rack-a/node-a/inference/source/openrouter/free"},
		PublishedModelNames: map[string]string{"route": "openrouter/free", "other": "openrouter/free-plus"},
	}
	want := execrecord.ClaudePickerModel{Display: "openrouter/free", NativeID: "roami-claude/roami.gateway/rack-a/node-a/inference/source/openrouter/free"}
	if got := claudePickerModels(gateway)["route"]; got != want {
		t.Fatalf("target = %v", got)
	}
	gateway.PublishedModelNames = nil
	if _, exists := claudePickerModels(gateway)["route"]; exists {
		t.Fatal("ambiguous display label accepted")
	}
	screen := "Select model\n  Your pick is the default for new sessions. For other models, use --model.\n" +
		"  ❯ 8. free ✔                          From gateway\n" +
		"    9. openrouter/free-plus             From gateway\n" +
		"   10. openrouter/free                  From gateway\n" +
		"    ↓ 12 more\n\n" + ClaudeModelSessionOnlyHint + "\n"
	if got, ok := claudePickerScreen(screen, want.Display); !ok || got != (claudeModelPicker{selected: 8, destination: 10, moreBelow: true}) {
		t.Fatalf("menu = %#v, %v", got, ok)
	}
	withEffort := strings.Replace(screen, ClaudeModelSessionOnlyHint, claudeModelEffortHint+ClaudeModelSessionOnlyHint, 1)
	if got, ok := claudePickerScreen(withEffort, want.Display); !ok || got.destination != 10 || got.selected != 8 {
		t.Fatalf("effort menu = %#v, %v", got, ok)
	}
	if _, ok := claudePickerScreen(strings.ReplaceAll(screen, ClaudeModelSessionOnlyHint, "Enter to save"), want.Display); ok {
		t.Fatal("default-only chooser accepted")
	}
	if _, ok := claudePickerScreen(strings.Replace(withEffort, ClaudeModelSessionOnlyHint, "Enter to save", 1), want.Display); ok {
		t.Fatal("effort footer without a session-only action accepted")
	}
	search := strings.Replace(screen, ClaudeModelSessionOnlyHint, claudeModelSearchHint, 1)
	if got, ok := claudePickerScreen(search, want.Display); !ok || got.navigateOnly || got.destination != 10 {
		t.Fatalf("search menu = %#v, %v", got, ok)
	}
	navigation := strings.Replace(screen, ClaudeModelSessionOnlyHint, claudeModelNavigationHint, 1)
	if got, ok := claudePickerScreen(navigation, want.Display); !ok || !got.navigateOnly || got.selected != 8 {
		t.Fatalf("navigation menu = %#v, %v", got, ok)
	}
	prompt := "Switch model?\n  ❯ 1. Yes, switch to openrouter/free\n    2. Cancel\n"
	if !claudePickerConfirmation(prompt, want.Display) || claudePickerConfirmation(prompt, "openrouter/free-plus") || claudePickerConfirmation(screen, want.Display) {
		t.Fatal("confirmation was not bound to exactly the selected target")
	}
}

type modelSelectionJournalHost struct {
	Host
	dir string
}

func (h modelSelectionJournalHost) Directory(key string) (string, error) {
	if key != "model-selection:original-command" {
		return "", errors.New("observation should only read the exact selection journal")
	}
	return h.dir, nil
}

func TestObserveClaudeModelUsesOnlyTheOriginalJournal(t *testing.T) {
	spec := execrecord.ModelSelectionSpec{
		Key: "original-command", PreparedFrom: "prepared-launch", ExpectedModel: "free", Model: "alternate",
	}
	dir := t.TempDir()
	s := Session{Host: modelSelectionJournalHost{dir: dir}}
	if err := journal.Write(filepath.Join(dir, "unsubmitted.json"), spec); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ObserveClaudeModel(context.Background(), spec); !errors.Is(err, claudePickerTargetUnconfirmed) {
		t.Fatalf("observation skipped its original unchanged receipt: %v", err)
	}
	if _, err := s.SelectClaudeModel(context.Background(), spec); !errors.Is(err, claudePickerTargetUnconfirmed) {
		t.Fatalf("late input bypassed the unchanged receipt: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "unsubmitted.json")); err != nil {
		t.Fatal(err)
	}

	receipt := execrecord.ClaudeModelSelection{ModelSelectionSpec: spec, SessionID: "original-session"}
	if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
		t.Fatal(err)
	}
	got, err := s.ObserveClaudeModel(context.Background(), spec)
	if err != nil || got != receipt {
		t.Fatalf("observation did not reuse the applied receipt: %+v %v", got, err)
	}
	spec.Model = "other"
	if _, err := s.ObserveClaudeModel(context.Background(), spec); err == nil || err.Error() != "SESSION_MODEL_SELECTION_KEY_CONFLICT" {
		t.Fatalf("observation accepted a different selection: %v", err)
	}
}
