package recovery

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryProofDetectsReplacement(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "workspace")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	first := DirectoryProof(dir)
	if first == "" {
		t.Fatal("expected non-empty directory proof")
	}
	if got := DirectoryProof(dir); got != first {
		t.Fatalf("directory proof changed for unchanged directory: %q vs %q", got, first)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if replaced := DirectoryProof(dir); replaced == "" {
		t.Fatal("expected non-empty proof for recreated directory")
	}
	if DirectoryProof(filepath.Join(root, "missing")) != "" {
		t.Fatal("missing directory must not produce a proof")
	}
}

func TestVerifyProofsRejectsMismatches(t *testing.T) {
	dir := t.TempDir()
	host := HostProof()
	dirProof := DirectoryProof(dir)
	if host != "" {
		if !VerifyProofs(host, dir, dirProof) {
			t.Fatal("matching host and directory proofs rejected")
		}
	}
	if VerifyProofs("tampered", dir, dirProof) {
		t.Fatal("tampered host proof accepted")
	}
	if VerifyProofs(host, dir, "tampered") {
		t.Fatal("tampered directory proof accepted")
	}
}

func TestClosureSealAndSettlementInvariants(t *testing.T) {
	yes, no := true, false
	if err := ValidateClosureState(ClosureState); err != nil {
		t.Fatalf("valid closure state rejected: %v", err)
	}
	if err := ValidateClosureState("idle"); err == nil || err.Error() != "SESSION_LIFECYCLE_UNAVAILABLE" {
		t.Fatalf("invalid closure state returned unexpected error: %v", err)
	}
	if got := ClosureMarkerPath("/var/roami", "res-1"); got != filepath.Join("/var/roami", "agents", "closed-sessions", "res-1.json") {
		t.Fatalf("unexpected closure marker path: %s", got)
	}
	if !IsSettledOutcome("succeeded", &yes, &yes) {
		t.Fatal("verified succeeded outcome rejected")
	}
	if IsSettledOutcome("succeeded", &yes, &no) || IsSettledOutcome("succeeded", nil, &yes) || IsSettledOutcome("running", &yes, &yes) {
		t.Fatal("unverified outcome treated as settled")
	}
	if !CanSealIdleSession("idle", "", false, false, "", 0, false, false) {
		t.Fatal("clean idle live session rejected for closure")
	}
	if CanSealIdleSession("idle", "", true, false, "", 0, false, false) {
		t.Fatal("live ended-idle session admitted for closure")
	}
	if !CanSealIdleSession("unknown", "SESSION_INTERRUPTED", true, true, "", 0, false, false) {
		t.Fatal("missing interrupted ended-idle session rejected for closure")
	}
	if CanSealIdleSession("idle", "", false, false, "active-key", 0, false, false) ||
		CanSealIdleSession("idle", "", false, false, "", 1, false, false) ||
		CanSealIdleSession("idle", "", false, false, "", 0, true, false) ||
		CanSealIdleSession("idle", "", false, false, "", 0, false, true) {
		t.Fatal("busy or conflicted session admitted for closure")
	}
}

func TestGradedStateConvergence(t *testing.T) {
	yes, no := true, false
	if got := ClassifyOutcome("running", nil, nil, false); got != LevelLive {
		t.Fatalf("got %q, want %q", got, LevelLive)
	}
	if got := ClassifyOutcome("failed", &yes, &no, false); got != LevelStoppedOutcomeUnknown {
		t.Fatalf("got %q, want %q", got, LevelStoppedOutcomeUnknown)
	}
	if got := ClassifyOutcome("succeeded", &yes, &yes, false); got != LevelSettled {
		t.Fatalf("got %q, want %q", got, LevelSettled)
	}
	if got := ClassifyOutcome("succeeded", &yes, &yes, true); got != LevelClosed {
		t.Fatalf("got %q, want %q", got, LevelClosed)
	}
	if got := ClassifyOutcome("unknown", nil, nil, false); got != LevelUncertain {
		t.Fatalf("got %q, want %q", got, LevelUncertain)
	}

	state, reason := MarkUnknown("busy", "", "SESSION_PROMPT_MISMATCH")
	if state != "unknown" || reason != "SESSION_PROMPT_MISMATCH" {
		t.Fatalf("unexpected transition: %q %q", state, reason)
	}
	state, reason = MarkUnknown("unknown", "SESSION_PROMPT_MISMATCH", "LATER_NOISE")
	if state != "unknown" || reason != "SESSION_PROMPT_MISMATCH" {
		t.Fatalf("first unknown reason was overwritten: %q %q", state, reason)
	}
}
