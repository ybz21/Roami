package agentexecution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/fsguard"
)

func (s Service) executionsRoot() string {
	return filepath.Join(s.Runtime.DataDir, "agents", "executions")
}

// LockReceiptPublication holds the exclusive host lease through ledger maintenance.
func (s Service) LockReceiptPublication() (func(), error) {
	return s.lockExecutionReceipts(true)
}

func (s Service) lockExecutionReceipts(exclusive bool) (func(), error) {
	if s.Runtime.DataDir == "" {
		return nil, fmt.Errorf("缺少执行回执锁的数据目录")
	}
	dir := filepath.Join(s.Runtime.DataDir, "locks")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := requireExecutionDirectory(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "execution-receipts.lock")
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("无法核实执行回执锁：%s", path)
	}
	f, err := fsguard.OpenNoFollow(path, true, true, 0600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("无法核实执行回执锁：%s", path)
	}
	var unlock func() error
	if exclusive {
		unlock, err = filelock.Lock(f, false, true)
	} else {
		unlock, err = journal.LockFile(context.Background(), f, true)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	release := func() { _ = unlock(); _ = f.Close() }
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) {
		release()
		return nil, fmt.Errorf("执行回执锁已变化：%s", path)
	}
	return release, nil
}

func (s Service) writeExecutionReceipt(dir string, receipt any) error {
	release, err := s.lockExecutionReceipts(false)
	if err != nil {
		return err
	}
	defer release()
	return journal.Write(filepath.Join(dir, "receipt.json"), receipt)
}

// OwnedSessionIDs reads persisted identities without reconciling executions or contacting a provider.
func (s Service) OwnedSessionIDs() (map[string]bool, error) {
	if err := requireExecutionDirectory(s.Runtime.DataDir); err != nil {
		return nil, err
	}
	root := s.executionsRoot()
	agents := filepath.Dir(root)
	if err := requireExecutionDirectory(agents); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := requireExecutionDirectory(root); err != nil {
		if errors.Is(err, os.ErrNotExist) && s.uninitializedLocalExecutions(agents) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("无法确认空的执行回执目录：%s", root)
	}
	owned := make(map[string]bool)
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if entry.Type()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("执行记录路径无法核实：%s", dir)
		}
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, "receipt.json")
		record, err := readExecutionOwnership(path)
		if err != nil {
			// Failed preflight can leave a launch directory before it journals a spec.
			if errors.Is(err, os.ErrNotExist) && missingExecutionPath(path) && missingExecutionPath(filepath.Join(dir, "spec.json")) {
				continue
			}
			return nil, fmt.Errorf("读取执行回执 %s: %w", path, err)
		}
		ids := []string{record.Session, record.SessionID}
		if record.Binding != nil {
			ids = append(ids, record.Binding.ID, record.Binding.Name)
		}
		known := false
		for _, id := range ids {
			if id != "" {
				owned[id] = true
				known = true
			}
		}
		if !known {
			switch record.State {
			case "preparing", "not_started", "native_running", "succeeded", "failed", "cancelled":
			default:
				return nil, fmt.Errorf("执行回执缺少可核实的会话标识：%s", path)
			}
		}
	}
	return owned, nil
}

func (s Service) uninitializedLocalExecutions(agents string) bool {
	data := s.Runtime.DataDir
	if data != s.Runtime.HomeDir {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(data); err != nil || resolved != data {
		return false
	}
	home, err := os.Lstat(data)
	if err != nil || !home.IsDir() || !fsguard.OwnedByCurrentUser(home) {
		return false
	}
	info, err := os.Lstat(agents)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	device, _, ok := fsguard.FileIdentity(home)
	if err != nil || !ok || !localExecutionDirectory(info, device) {
		return false
	}
	entries, err := os.ReadDir(agents)
	// The model catalog can create agents/professional before any execution is journaled.
	if err != nil || len(entries) != 1 || entries[0].Name() != "professional" {
		return false
	}
	professional, err := os.Lstat(filepath.Join(agents, "professional"))
	return err == nil && localExecutionDirectory(professional, device)
}

func localExecutionDirectory(info os.FileInfo, device uint64) bool {
	actual, _, ok := fsguard.FileIdentity(info)
	return ok && actual == device && info.IsDir() && fsguard.OwnedByCurrentUser(info)
}

type executionOwnership struct {
	Receipt
	ClaudeModelSelection
}

func readExecutionOwnership(path string) (executionOwnership, error) {
	var record executionOwnership
	info, err := os.Lstat(path)
	if err != nil {
		return record, err
	}
	if !info.Mode().IsRegular() {
		return record, fmt.Errorf("执行回执需要为普通文件")
	}
	f, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return record, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return record, err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return record, fmt.Errorf("执行回执在读取期间发生变化")
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return record, err
	}
	err = json.Unmarshal(data, &record)
	return record, err
}

func requireExecutionDirectory(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("无法核实执行目录：%s", path)
	}
	return nil
}

func missingExecutionPath(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, os.ErrNotExist)
}
