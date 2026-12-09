package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/session/driver"
	sessionrecovery "github.com/ybz21/Roami/internal/session/recovery"
)

var evidenceDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Workspace matches the persisted execution workspace JSON shape.
type Workspace struct {
	ID        string `json:"workspaceId,omitempty"`
	ProjectID string `json:"projectId,omitempty"`
	Directory string `json:"directory"`
	Branch    string `json:"branch,omitempty"`
	Base      string `json:"base,omitempty"`
	StartOID  string `json:"startOid,omitempty"`
}

// NativeReceipt matches the persisted receipt JSON shape for native executions.
type NativeReceipt struct {
	Session         string     `json:"session,omitempty"`
	State           string     `json:"state"`
	Workspace       *Workspace `json:"workspace,omitempty"`
	DeadlineMS      int64      `json:"deadlineMs,omitempty"`
	ConfiguredModel string     `json:"configuredModel,omitempty"`
	ClassifierModel string     `json:"classifierModel,omitempty"`
	RecoveredFrom   string     `json:"recoveredFrom,omitempty"`
}

// NativeResult matches the persisted result JSON shape for native executions.
type NativeResult struct {
	ErrorCode        string `json:"errorCode,omitempty"`
	ExecutionStarted *bool  `json:"executionStarted,omitempty"`
	ExitCodeSource   string `json:"exitCodeSource,omitempty"`
	Failure          any    `json:"failure,omitempty"`
	InputStopped     *bool  `json:"inputStopped,omitempty"`
	OutcomeKnown     *bool  `json:"outcomeKnown,omitempty"`
	StopEvidence     string `json:"stopEvidenceSha256,omitempty"`
	State            string `json:"state"`
	Summary          string `json:"summary"`
	ExitCode         int    `json:"exitCode"`
	Stderr           string `json:"stderr,omitempty"`
	Output           string `json:"output,omitempty"`
	FinishedMS       int64  `json:"finishedMs"`
}

// WorkspacePort injects workspace preparation, exclusive writer leasing, and
// host receipt locking without pulling terminal or worktree packages into driver/api.
type WorkspacePort interface {
	PrepareWorkspace(ctx context.Context, spec driver.NativeHoldSpec, launchHash string) (Workspace, error)
	PreparationCode(err error) string
	ClaimWorkspace(ctx context.Context, directory, launchKey string) (func(), error)
	WorkspaceClaimResult(err error) any
	LockWorkspaceWriter(ctx context.Context, directory string) (root string, release func(), err error)
	WriteReceipt(dir string, receipt any) error
}

// Hold prepares a native workspace through the injected WorkspacePort and holds
// the exclusive writer lease until explicit stop confirmation arrives on input.
func (d *Driver) Hold(ctx context.Context, spec driver.NativeHoldSpec, input *json.Decoder, output io.Writer) error {
	if d.options.Workspace == nil {
		return fmt.Errorf("NATIVE_WORKSPACE_PORT_UNAVAILABLE")
	}
	if spec.Executor != KindNative || spec.SessionID != "" || !validTimeout(spec.TimeoutSeconds) ||
		(spec.ProjectID == "" && !filepath.IsAbs(spec.Directory)) ||
		(spec.ProjectID != "" && spec.Directory != "") ||
		(spec.ProjectID == "" && (spec.WorkspaceID != "" || spec.Base != "" || spec.Remote != "")) ||
		(spec.WorkspaceID != "" && (spec.Base != "" || spec.Remote != "")) {
		return fmt.Errorf("INVALID_NATIVE_WORKSPACE_SPEC")
	}
	dir, err := d.executionDir(spec.Key)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	unlock, err := lockJournalPath(filepath.Join(dir, "launch.lock"))
	if err != nil {
		return err
	}
	defer func() { unlock() }()
	if _, err = os.Stat(filepath.Join(dir, "spec.json")); !os.IsNotExist(err) {
		return fmt.Errorf("NATIVE_WORKSPACE_ALREADY_USED")
	}
	if err = writeAtomicJSON(filepath.Join(dir, "spec.json"), spec); err != nil {
		return err
	}
	deadline := computeDeadline(spec.TimeoutSeconds)
	ctx, cancel := deadlineContext(ctx, deadline)
	defer cancel()
	receipt := NativeReceipt{State: "preparing", DeadlineMS: deadline}
	if err = d.options.Workspace.WriteReceipt(dir, receipt); err != nil {
		return err
	}
	workspace, err := d.options.Workspace.PrepareWorkspace(ctx, spec, filepath.Base(dir))
	if err != nil {
		_ = json.NewEncoder(output).Encode(map[string]string{"state": "failed", "errorCode": d.options.Workspace.PreparationCode(err)})
		return err
	}
	lease, err := d.options.Workspace.ClaimWorkspace(ctx, workspace.Directory, spec.Key)
	if err != nil {
		result := d.options.Workspace.WorkspaceClaimResult(err)
		if problem := writeAtomicJSON(filepath.Join(dir, "result.json"), result); problem != nil {
			return problem
		}
		if problem := json.NewEncoder(output).Encode(result); problem != nil {
			return problem
		}
		return err
	}
	defer lease()
	if err = os.WriteFile(filepath.Join(dir, "started"), nil, 0600); err != nil {
		return err
	}
	receipt.Workspace, receipt.State = &workspace, "native_running"
	if err = d.options.Workspace.WriteReceipt(dir, receipt); err != nil {
		return err
	}
	unlock()
	unlock = func() {}
	encoder := json.NewEncoder(output)
	if err = encoder.Encode(receipt); err != nil {
		return err
	}
	type confirmation struct {
		State   string `json:"state"`
		Stopped bool   `json:"stopped"`
	}
	type received struct {
		frame confirmation
		err   error
	}
	finished := make(chan received, 1)
	go func() {
		var frame confirmation
		err := input.Decode(&frame)
		finished <- received{frame, err}
	}()
	select {
	case <-ctx.Done():
		return fmt.Errorf("NATIVE_WORKSPACE_OUTCOME_UNKNOWN")
	case value := <-finished:
		if value.err != nil || !value.frame.Stopped || (value.frame.State != "succeeded" && value.frame.State != "failed" && value.frame.State != "cancelled") {
			return fmt.Errorf("NATIVE_WORKSPACE_OUTCOME_UNKNOWN")
		}
		result := NativeResult{State: value.frame.State, Summary: "NATIVE_TOOLS_STOPPED", FinishedMS: time.Now().UnixMilli()}
		if err = writeAtomicJSON(filepath.Join(dir, "result.json"), result); err != nil {
			return err
		}
		return encoder.Encode(map[string]bool{"released": true})
	}
}

// Reconcile releases a native workspace fence using trusted local stop evidence
// without replaying work or promoting stop confirmation to a known outcome.
func (d *Driver) Reconcile(ctx context.Context, key string, proof driver.NativeStopConfirmation) (driver.NativeReconciliation, error) {
	empty := driver.NativeReconciliation{}
	if d.options.Workspace == nil {
		return empty, fmt.Errorf("NATIVE_WORKSPACE_PORT_UNAVAILABLE")
	}
	if !proof.Stopped || !evidenceDigestPattern.MatchString(proof.EvidenceSHA256) {
		return empty, fmt.Errorf("INVALID_NATIVE_STOP_EVIDENCE")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	dir, err := d.executionDir(key)
	if err != nil {
		return empty, err
	}
	launchLock, err := os.OpenFile(filepath.Join(dir, "launch.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return empty, err
	}
	defer launchLock.Close()
	unlock, err := filelock.Lock(launchLock, false, true)
	if err != nil {
		return empty, fmt.Errorf("NATIVE_RECONCILIATION_BUSY")
	}
	defer func() { _ = unlock() }()
	var spec driver.NativeHoldSpec
	var receipt NativeReceipt
	if readJSON(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Key != key || spec.Executor != KindNative ||
		readJSON(filepath.Join(dir, "receipt.json"), &receipt) != nil || receipt.State != "native_running" ||
		receipt.Workspace == nil || receipt.Workspace.ID == "" {
		return empty, fmt.Errorf("NATIVE_RECONCILIATION_BINDING_MISSING")
	}
	ack := driver.NativeReconciliation{
		Released:       true,
		InputStopped:   true,
		LaunchKey:      key,
		WorkspaceID:    receipt.Workspace.ID,
		EvidenceSHA256: proof.EvidenceSHA256,
	}
	var result NativeResult
	hasResult := false
	if err = readJSON(filepath.Join(dir, "result.json"), &result); err == nil {
		if result.Summary != "NATIVE_TOOLS_STOPPED" && result.Summary != "NATIVE_STOP_CONFIRMED_OUTCOME_UNKNOWN" {
			return empty, fmt.Errorf("NATIVE_RECONCILIATION_RESULT_CONFLICT")
		}
		if result.State != "succeeded" && result.State != "failed" && result.State != "cancelled" {
			return empty, fmt.Errorf("NATIVE_RECONCILIATION_RESULT_CONFLICT")
		}
		if result.Summary == "NATIVE_STOP_CONFIRMED_OUTCOME_UNKNOWN" &&
			(sessionrecovery.ClassifyOutcome(result.State, result.InputStopped, result.OutcomeKnown, false) != sessionrecovery.LevelStoppedOutcomeUnknown ||
				result.OutcomeKnown == nil || *result.OutcomeKnown ||
				!evidenceDigestPattern.MatchString(result.StopEvidence)) {
			return empty, fmt.Errorf("NATIVE_RECONCILIATION_RESULT_CONFLICT")
		}
		hasResult = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	root, release, err := d.options.Workspace.LockWorkspaceWriter(ctx, receipt.Workspace.Directory)
	if err != nil {
		if hasResult && err.Error() == "WORKSPACE_BUSY" {
			var writer struct {
				Key string `json:"key"`
			}
			if readJSON(filepath.Join(root, "writer.json"), &writer) == nil && writer.Key != "" && writer.Key != key {
				ack.Reused = true
				return ack, nil
			}
		}
		return empty, err
	}
	defer release()
	if hasResult {
		ack.Reused = true
		return ack, nil
	}
	var writer struct {
		Key string `json:"key"`
	}
	if readJSON(filepath.Join(root, "writer.json"), &writer) != nil || writer.Key != key {
		return empty, fmt.Errorf("NATIVE_RECONCILIATION_WRITER_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	stopped, known := true, false
	result = NativeResult{
		State:        "failed",
		Summary:      "NATIVE_STOP_CONFIRMED_OUTCOME_UNKNOWN",
		FinishedMS:   time.Now().UnixMilli(),
		InputStopped: &stopped,
		OutcomeKnown: &known,
		StopEvidence: proof.EvidenceSHA256,
	}
	if err = writeAtomicJSON(filepath.Join(dir, "result.json"), result); err != nil {
		return empty, err
	}
	return ack, nil
}

func (d *Driver) executionDir(key string) (string, error) {
	if key == "" || len(key) > 300 {
		return "", fmt.Errorf("INVALID_LAUNCH_KEY")
	}
	hash := sha256.Sum256([]byte(key))
	return filepath.Join(d.options.DataDir, "agents", "executions", hex.EncodeToString(hash[:])), nil
}

func validTimeout(seconds int) bool {
	return seconds >= 0 && int64(seconds) <= math.MaxInt64/int64(time.Second)
}

func computeDeadline(seconds int) int64 {
	if seconds == 0 {
		return 0
	}
	return time.Now().Add(time.Duration(seconds) * time.Second).UnixMilli()
}

func deadlineContext(parent context.Context, deadlineMS int64) (context.Context, context.CancelFunc) {
	if deadlineMS == 0 {
		return context.WithCancel(parent)
	}
	return context.WithDeadline(parent, time.UnixMilli(deadlineMS))
}

func lockJournalPath(path string) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	limit := 5 * time.Second
	if configured, err := time.ParseDuration(os.Getenv("ROAMI_EXECUTION_LOCK_TIMEOUT")); err == nil && configured > 0 && configured <= time.Minute {
		limit = configured
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	unlock, err := filelock.LockContext(ctx, f, false)
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = unlock(); _ = f.Close() }, nil
}

func writeAtomicJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".receipt-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, value)
}
