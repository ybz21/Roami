package agentexecution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type nativeStubBackend struct {
	mu             sync.Mutex
	dataDir        string
	sessions       map[string]sessionbackend.SessionState
	observeErr     error
	submitErr      error
	writeErr       error
	promptFile     string
	submitsFile    string
	keysFile       string
	screenFile     string
	failSubmitFile string
	onObserve      func(sessionID string) (sessionbackend.SessionState, error, bool)
	onCapture      func(target sessionbackend.Target, opts sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error, bool)
	onSubmit       func(target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error, bool)
	onWriteInput   func(target sessionbackend.Target, data []byte) (error, bool)
}

func newNativeStub(dataDir string) *nativeStubBackend {
	return &nativeStubBackend{
		dataDir:        dataDir,
		sessions:       map[string]sessionbackend.SessionState{},
		promptFile:     filepath.Join(dataDir, "prompt"),
		submitsFile:    filepath.Join(dataDir, "submits"),
		screenFile:     filepath.Join(dataDir, "screen"),
		failSubmitFile: filepath.Join(dataDir, "fail-submit"),
	}
}

func (b *nativeStubBackend) setBinding(binding SessionBinding) {
	b.mu.Lock()
	defer b.mu.Unlock()
	createdNS, _ := strconv.ParseInt(binding.Created, 10, 64)
	if createdNS <= 0 {
		createdNS = 1792200000_000000000
	}
	procID := binding.NativeProcess
	if procID == "" {
		procID = fmt.Sprintf("linux:%d:fixture", binding.PID)
	}
	b.sessions[binding.ID] = sessionbackend.SessionState{
		SessionID:      binding.ID,
		Label:          "label",
		Backend:        sessionbackend.BackendNative,
		HostInstanceID: binding.Server,
		Status:         sessionbackend.StatusAlive,
		ActivePaneID:   binding.Pane,
		PaneProcesses:  []sessionbackend.PaneProcess{{PaneID: binding.Pane, PID: binding.PID, ProcessID: procID}},
		PID:            binding.PID,
		ProcessID:      procID,
		Cwd:            binding.Directory,
		CreatedAt:      time.Unix(0, createdNS),
	}
}

func (b *nativeStubBackend) setAttached(id string, n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if st, ok := b.sessions[id]; ok {
		st.Attached = n
		b.sessions[id] = st
	}
}

func (b *nativeStubBackend) removeSession(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.sessions, id)
}

func (b *nativeStubBackend) Kind() sessionbackend.BackendKind { return sessionbackend.BackendNative }
func (b *nativeStubBackend) Capabilities() sessionbackend.CapabilitySet {
	return sessionbackend.CapabilitySet{ManagedSubmit: true, ProcessInspect: true}
}

func (b *nativeStubBackend) Create(_ context.Context, spec sessionbackend.CreateSpec) (sessionbackend.SessionRef, error) {
	return sessionbackend.SessionRef{SessionID: spec.SessionID, Label: spec.Label, Backend: sessionbackend.BackendNative, HostInstanceID: "fixture-server", PaneID: "p-1"}, nil
}

func (b *nativeStubBackend) Observe(_ context.Context, sessionID string) (sessionbackend.SessionState, error) {
	b.mu.Lock()
	onObs := b.onObserve
	obsErr := b.observeErr
	st, ok := b.sessions[sessionID]
	b.mu.Unlock()
	if onObs != nil {
		if custom, err, handled := onObs(sessionID); handled {
			return custom, err
		}
	}
	if obsErr != nil {
		return sessionbackend.SessionState{SessionID: sessionID, Status: sessionbackend.StatusUnknown}, obsErr
	}
	if !ok {
		return sessionbackend.SessionState{SessionID: sessionID, Status: sessionbackend.StatusExited}, sessionbackend.ErrSessionNotFound
	}
	return st, nil
}

func (b *nativeStubBackend) List(_ context.Context) ([]sessionbackend.SessionSummary, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.observeErr != nil {
		return nil, b.observeErr
	}
	out := make([]sessionbackend.SessionSummary, 0, len(b.sessions))
	for _, st := range b.sessions {
		out = append(out, sessionbackend.SessionSummary{
			ID: st.SessionID, Label: st.Label, Backend: sessionbackend.BackendNative,
			HostInstanceID: st.HostInstanceID, Status: st.Status, Dir: st.Cwd, PID: st.PID,
			CreatedAt: st.CreatedAt,
		})
	}
	return out, nil
}

func (b *nativeStubBackend) Close(_ context.Context, sessionID string) error {
	b.removeSession(sessionID)
	return nil
}

func (b *nativeStubBackend) Rename(_ context.Context, sessionID, label string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if st, ok := b.sessions[sessionID]; ok {
		st.Label = label
		b.sessions[sessionID] = st
	}
	return nil
}

func (b *nativeStubBackend) Attach(_ context.Context, _ sessionbackend.Target, _ sessionbackend.AttachOpts) (sessionbackend.PaneStream, error) {
	return nil, sessionbackend.ErrUnsupported
}

func (b *nativeStubBackend) ClaimControl(_ context.Context, target sessionbackend.Target, clientID string) (sessionbackend.ControlLease, error) {
	return sessionbackend.ControlLease{PaneID: target.PaneID, Controller: clientID, ControlGen: 1}, nil
}

func (b *nativeStubBackend) ReleaseControl(_ context.Context, _ sessionbackend.Target, _ string, _ uint64) error {
	return nil
}

func (b *nativeStubBackend) WriteInput(_ context.Context, target sessionbackend.Target, _ uint64, data []byte) error {
	b.mu.Lock()
	onWrite := b.onWriteInput
	writeErr := b.writeErr
	keysFile := b.keysFile
	b.mu.Unlock()
	if onWrite != nil {
		if err, handled := onWrite(target, data); handled {
			return err
		}
	}
	if keysFile != "" {
		f, err := os.OpenFile(keysFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%s %x\n", target.PaneID, data)
			_ = f.Close()
		}
	}
	return writeErr
}

func (b *nativeStubBackend) Submit(_ context.Context, target sessionbackend.Target, req sessionbackend.SubmitReq) (sessionbackend.SubmitReceipt, error) {
	b.mu.Lock()
	onSub := b.onSubmit
	subErr := b.submitErr
	promptFile := b.promptFile
	submitsFile := b.submitsFile
	failFile := b.failSubmitFile
	b.mu.Unlock()
	if onSub != nil {
		if rec, err, handled := onSub(target, req); handled {
			return rec, err
		}
	}
	if promptFile != "" {
		_ = os.WriteFile(promptFile, []byte(req.Payload), 0600)
	}
	if submitsFile != "" {
		f, err := os.OpenFile(submitsFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err == nil {
			_, _ = f.WriteString("submitted\n")
			_ = f.Close()
		}
	}
	if failFile != "" {
		if _, err := os.Stat(failFile); err == nil {
			return sessionbackend.SubmitReceipt{}, errors.New("submit failed")
		}
	}
	if subErr != nil {
		return sessionbackend.SubmitReceipt{}, subErr
	}
	return sessionbackend.SubmitReceipt{RequestID: req.RequestID, Accepted: true, At: time.Now()}, nil
}

func (b *nativeStubBackend) Resize(_ context.Context, _ sessionbackend.Target, _ uint64, _, _ uint16) error {
	return nil
}

func (b *nativeStubBackend) MoveCursor(_ context.Context, _ sessionbackend.Target, _ uint64, _, _ int) error {
	return nil
}

func (b *nativeStubBackend) Capture(_ context.Context, target sessionbackend.Target, opts sessionbackend.CaptureOpts) (sessionbackend.CaptureResult, error) {
	b.mu.Lock()
	onCap := b.onCapture
	screenFile := b.screenFile
	b.mu.Unlock()
	if onCap != nil {
		if res, err, handled := onCap(target, opts); handled {
			return res, err
		}
	}
	text := "────\n❯\n────\n"
	if screenFile != "" {
		if raw, err := os.ReadFile(screenFile); err == nil {
			text = string(raw)
		}
	}
	return sessionbackend.CaptureResult{Text: text}, nil
}

func stubOf(s Service) *nativeStubBackend {
	return s.Backend.(*nativeStubBackend)
}

func persistentHelperCmd(t *testing.T, testName string) *exec.Cmd {
	t.Helper()
	if systemdRun, err := exec.LookPath("systemd-run"); err == nil {
		unit := fmt.Sprintf("roami-native-pane-test-%d-%d.scope", os.Getpid(), time.Now().UnixNano())
		return exec.Command(systemdRun, "--user", "--scope", "--quiet", "--unit="+unit, os.Args[0], "-test.run=^"+testName+"$")
	}
	return exec.Command(os.Args[0], "-test.run=^"+testName+"$")
}
