package agentlifecycle

import (
	"context"
	"strings"
	"testing"
)

type stubInteractivePreparer struct {
	kind       string
	args       []string
	resumeArgs []string
	clearUUID  bool
	onKind     func()
}

func (p *stubInteractivePreparer) Kind() string {
	if p.onKind != nil {
		p.onKind()
	}
	return p.kind
}

func (p *stubInteractivePreparer) PrepareInteractive(_ context.Context, _ SessionOptions) ([]string, error) {
	return p.args, nil
}

func (p *stubInteractivePreparer) ResumeArgs(conversation string) ([]string, bool) {
	out := make([]string, len(p.resumeArgs))
	for i, arg := range p.resumeArgs {
		if arg == "$CONV" {
			out[i] = conversation
		} else {
			out[i] = arg
		}
	}
	return out, p.clearUUID
}

func TestInteractivePreparerRegistrySafetyAndLookup(t *testing.T) {
	for _, builtin := range []string{"claude", "codex"} {
		if !HasInteractivePreparer(builtin) {
			t.Fatalf("missing built-in preparer %q", builtin)
		}
		if err := RegisterInteractivePreparer(&stubInteractivePreparer{kind: builtin}); err == nil || !strings.Contains(err.Error(), "INTERACTIVE_PREPARER_ALREADY_REGISTERED") {
			t.Fatalf("duplicate %s preparer err=%v", builtin, err)
		}
	}

	var typedNil *stubInteractivePreparer
	for _, invalid := range []InteractivePreparer{nil, typedNil, &stubInteractivePreparer{kind: ""}} {
		if err := RegisterInteractivePreparer(invalid); err == nil || err.Error() != "INVALID_INTERACTIVE_PREPARER" {
			t.Fatalf("RegisterInteractivePreparer(%#v) err=%v", invalid, err)
		}
	}

	const customKind = "stub-preparer"
	custom := &stubInteractivePreparer{
		kind:       customKind,
		args:       []string{"--hook", "custom"},
		resumeArgs: []string{"--conversation", "$CONV"},
		clearUUID:  true,
	}
	if err := RegisterInteractivePreparer(custom); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		interactivePreparersMu.Lock()
		delete(interactivePreparers, customKind)
		interactivePreparersMu.Unlock()
	})

	args, supported, err := PrepareInteractive(context.Background(), customKind, SessionOptions{})
	if err != nil || !supported || len(args) != 2 || args[0] != "--hook" || args[1] != "custom" {
		t.Fatalf("PrepareInteractive=%v %v %v", args, supported, err)
	}
	resumeArgs, clearUUID, ok := ResumeInteractiveArgs(customKind, "conv-42")
	if !ok || !clearUUID || len(resumeArgs) != 2 || resumeArgs[0] != "--conversation" || resumeArgs[1] != "conv-42" {
		t.Fatalf("ResumeInteractiveArgs=%v %v %v", resumeArgs, clearUUID, ok)
	}
}
