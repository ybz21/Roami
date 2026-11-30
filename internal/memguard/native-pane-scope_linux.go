package memguard

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// NativePaneScope holds the verified cgroup instance for the pane's lifetime.
type NativePaneScope struct {
	dir    *os.File
	kill   *os.File
	events *os.File
}

// WithNativePaneScope keeps the scope alive while start forks into its cgroup FD.
func WithNativePaneScope(ctx context.Context, limits Limits, start func(fd int) error) (*NativePaneScope, error) {
	binary, err := exec.LookPath("systemd-run")
	if err != nil {
		return nil, err
	}
	if limits.Off() || !available() {
		return nil, errors.New("dedicated memory scope unavailable")
	}
	controller := cgroupPath(os.Getpid())
	if !filepath.IsAbs(controller) || filepath.Clean(controller) != controller {
		return nil, errors.New("controller cgroup unavailable")
	}
	unit := "roami-native-pane-" + strings.ToLower(rand.Text()) + ".scope"
	ctx, cancel := context.WithTimeout(ctx, applyWait)
	defer cancel()
	args := []string{"--user", "--scope", "--quiet", "--collect", "--unit", unit}
	for _, property := range limits.properties() {
		args = append(args, "--property", property)
	}
	// The keeper blocks before the pane starts, so a failed setup cannot execute the pane command.
	keeper := exec.CommandContext(ctx, binary, append(args, "--", "/bin/cat")...)
	input, err := keeper.StdinPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	keeper.Stderr = &stderr
	if err := keeper.Start(); err != nil {
		_ = input.Close()
		return nil, err
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = keeper.Wait()
		close(done)
	}()
	defer func() {
		_ = input.Close()
		<-done
	}()

	var lastErr error
	ticker := time.NewTicker(applyRetry)
	defer ticker.Stop()
	for {
		pid := keeper.Process.Pid
		path := cgroupPath(pid)
		if filepath.Base(path) == unit {
			scope, err := openNativePaneScope(ctx, pid, path, controller, unit)
			if err == nil {
				err = ctx.Err()
				if err == nil {
					err = start(int(scope.dir.Fd()))
				}
				if err != nil {
					scope.Close()
					return nil, err
				}
				return scope, nil
			}
			lastErr = err
		}
		select {
		case <-done:
			if waitErr != nil {
				return nil, fmt.Errorf("start native pane scope: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
			}
			return nil, errors.New("scope keeper exited before pane launch")
		case <-ctx.Done():
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}

func openNativePaneScope(ctx context.Context, pid int, path, controller, unit string) (*NativePaneScope, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Base(path) != unit ||
		controller == path || strings.HasPrefix(controller, path+"/") {
		return nil, errors.New("native pane scope overlaps the controller")
	}
	fd, err := unix.Open("/sys/fs/cgroup"+path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), path)
	if err := verifyNativePaneScope(ctx, dir, pid, unit); err != nil {
		dir.Close()
		return nil, err
	}
	kill, err := openScopeFile(dir, "cgroup.kill", unix.O_WRONLY)
	if err != nil {
		dir.Close()
		return nil, fmt.Errorf("open pane scope cgroup.kill: %w", err)
	}
	events, err := openScopeFile(dir, "cgroup.events", unix.O_RDONLY)
	if err != nil {
		kill.Close()
		dir.Close()
		return nil, err
	}
	return &NativePaneScope{dir: dir, kill: kill, events: events}, nil
}

func (s *NativePaneScope) Close() {
	if s.events == nil {
		return
	}
	_ = s.kill.Close()
	_ = s.events.Close()
	_ = s.dir.Close()
	s.kill, s.events, s.dir = nil, nil, nil
}

// ReleaseIfEmpty drops the handles after natural exit without losing a populated scope.
func (s *NativePaneScope) ReleaseIfEmpty() bool {
	empty, err := s.empty()
	if err == nil && empty {
		s.Close()
		return true
	}
	return false
}

// Stop escalates to cgroup.kill only in the pinned scope, including detached descendants.
func (s *NativePaneScope) Stop(ctx context.Context, grace time.Duration) error {
	empty, err := s.empty()
	if err != nil || empty {
		return err
	}
	s.signalTerm()
	graceCtx, cancel := context.WithTimeout(ctx, grace)
	err = s.waitEmpty(graceCtx)
	cancel()
	if err == nil {
		return nil
	}
	if _, err := s.kill.WriteAt([]byte("1"), 0); err != nil {
		if empty, observationErr := s.empty(); observationErr == nil && empty {
			return nil
		}
		return fmt.Errorf("stop native pane scope: %w", err)
	}
	killCtx, stopWait := context.WithTimeout(context.WithoutCancel(ctx), applyWait)
	defer stopWait()
	if err := s.waitEmpty(killCtx); err != nil {
		return fmt.Errorf("native pane scope still populated: %w", err)
	}
	return nil
}

func (s *NativePaneScope) signalTerm() {
	raw, err := readScopeFile(s.dir, "cgroup.procs")
	if err != nil {
		return
	}
	pidfds := make(map[string]int)
	for _, entry := range strings.Fields(raw) {
		if _, pinned := pidfds[entry]; pinned {
			continue
		}
		pid, err := strconv.Atoi(entry)
		if err != nil || pid <= 0 {
			continue
		}
		if fd, err := unix.PidfdOpen(pid, 0); err == nil {
			pidfds[entry] = fd
			defer unix.Close(fd)
		}
	}
	// Membership must be checked again after pinning PIDs that could have been reused.
	raw, err = readScopeFile(s.dir, "cgroup.procs")
	if err != nil {
		return
	}
	for _, entry := range strings.Fields(raw) {
		if fd, ok := pidfds[entry]; ok {
			_ = unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0)
		}
	}
}

func (s *NativePaneScope) waitEmpty(ctx context.Context) error {
	ticker := time.NewTicker(applyRetry)
	defer ticker.Stop()
	for {
		if empty, err := s.empty(); err != nil || empty {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *NativePaneScope) empty() (bool, error) {
	if s.events == nil {
		return true, nil
	}
	var events [128]byte
	n, err := s.events.ReadAt(events[:], 0)
	if errors.Is(err, unix.ENODEV) || errors.Is(err, unix.ENOENT) {
		return true, nil // The pinned cgroup has been removed.
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	for _, line := range strings.Split(string(events[:n]), "\n") {
		switch line {
		case "populated 0":
			return true, nil
		case "populated 1":
			return false, nil
		}
	}
	return false, errors.New("native pane scope population unavailable")
}

func verifyNativePaneScope(ctx context.Context, dir *os.File, pid int, unit string) error {
	pids, err := readScopeFile(dir, "cgroup.procs")
	if err != nil || strings.TrimSpace(pids) != strconv.Itoa(pid) {
		return errors.New("native pane scope has unexpected processes")
	}
	stat, err := readScopeFile(dir, "cgroup.stat")
	if err != nil || !strings.HasPrefix(stat, "nr_descendants 0\n") {
		return errors.New("native pane scope has unexpected descendants")
	}
	// Read systemd's parsed values so suffixed amounts, infinity and byte rounding agree with the kernel.
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "show", "--property=MemoryMax,MemoryHigh,MemorySwapMax", unit).Output()
	if err != nil {
		return err
	}
	values := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			values[key] = value
		}
	}
	for _, limit := range [][2]string{{"MemoryMax", "memory.max"}, {"MemoryHigh", "memory.high"}, {"MemorySwapMax", "memory.swap.max"}} {
		want := values[limit[0]]
		if want == "infinity" && limit[0] != "MemoryMax" {
			want = "max"
		} else {
			n, err := strconv.ParseUint(want, 10, 64)
			page := uint64(os.Getpagesize())
			if err != nil || (limit[0] == "MemoryMax" && n < page) {
				return fmt.Errorf("invalid scope property %s", limit[0])
			}
			want = strconv.FormatUint(n/page*page, 10)
		}
		got, err := readScopeFile(dir, limit[1])
		if err != nil || strings.TrimSpace(got) != want {
			return fmt.Errorf("native pane scope %s did not read back as %s", limit[1], want)
		}
	}
	return nil
}

func readScopeFile(dir *os.File, name string) (string, error) {
	file, err := openScopeFile(dir, name, unix.O_RDONLY)
	if err != nil {
		return "", err
	}
	defer file.Close()
	raw, err := io.ReadAll(file)
	return string(raw), err
}

func openScopeFile(dir *os.File, name string, mode int) (*os.File, error) {
	fd, err := unix.Openat(int(dir.Fd()), name, mode|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
