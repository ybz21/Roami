package memguard

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/fsguard"
	"golang.org/x/sys/unix"
)

type LegacyPaneScope struct {
	NativePaneScope
	freeze *os.File
}

// OpenLegacyPaneScope pins the old pane's dedicated cgroup for a scoped migration.
func OpenLegacyPaneScope(path string, verify func([]int) bool) (*LegacyPaneScope, error) {
	scope, err := openLegacyPaneScope(path)
	if err != nil {
		return nil, err
	}
	if err := scope.VerifyMembers(verify); err != nil {
		scope.Close()
		return nil, err
	}
	return scope, nil
}

func openLegacyPaneScope(path string) (*LegacyPaneScope, error) {
	const root = "/sys/fs/cgroup"
	controller := cgroupDir(os.Getpid())
	if !IsLegacyPaneScope(path) || controller == "" ||
		controller == path || strings.HasPrefix(controller, path+"/") || !isCgroup2Filesystem(root) {
		return nil, errors.New("invalid legacy pane scope")
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	dir := os.NewFile(uintptr(fd), path)
	kill, err := openScopeFile(dir, "cgroup.kill", unix.O_WRONLY)
	if err != nil {
		dir.Close()
		return nil, err
	}
	events, err := openScopeFile(dir, "cgroup.events", unix.O_RDONLY)
	if err != nil {
		kill.Close()
		dir.Close()
		return nil, err
	}
	scope := NativePaneScope{dir: dir, kill: kill, events: events}
	freeze, err := openScopeFile(dir, "cgroup.freeze", unix.O_WRONLY)
	if err != nil {
		scope.Close()
		return nil, err
	}
	return &LegacyPaneScope{NativePaneScope: scope, freeze: freeze}, nil
}

func (s *LegacyPaneScope) Identity() string {
	info, err := s.dir.Stat()
	if err != nil {
		return ""
	}
	dev, inode, ok := fsguard.FileIdentity(info)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d:%d", dev, inode)
}

// ThawRecordedLegacyScope can roll back a freeze even after exact membership changed.
func ThawRecordedLegacyScope(path, identity string) error {
	scope, err := openLegacyPaneScope(path)
	if err != nil {
		return err
	}
	defer scope.Close()
	if identity == "" || scope.Identity() != identity {
		return errors.New("legacy pane scope identity changed")
	}
	return scope.Thaw()
}

func (s *LegacyPaneScope) VerifyMembers(verify func([]int) bool) error {
	return verifyLegacyPaneScope(s.dir, verify)
}

func (s *LegacyPaneScope) Close() {
	_ = s.freeze.Close()
	s.NativePaneScope.Close()
}

func (s *LegacyPaneScope) Frozen() (bool, error) {
	events, err := readScopeFile(s.dir, "cgroup.events")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(events, "\n") {
		switch line {
		case "frozen 0":
			return false, nil
		case "frozen 1":
			return true, nil
		}
	}
	return false, errors.New("legacy pane scope freeze state unavailable")
}

func (s *LegacyPaneScope) Freeze(ctx context.Context) error {
	if _, err := s.freeze.WriteAt([]byte("1"), 0); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, applyWait)
	defer cancel()
	ticker := time.NewTicker(applyRetry)
	defer ticker.Stop()
	for {
		if frozen, err := s.Frozen(); err != nil || frozen {
			return err
		}
		select {
		case <-wait.Done():
			return wait.Err()
		case <-ticker.C:
		}
	}
}

func (s *LegacyPaneScope) Thaw() error {
	_, err := s.freeze.WriteAt([]byte("0"), 0)
	return err
}

func (s *LegacyPaneScope) StopFrozen(ctx context.Context) (bool, error) {
	if _, err := s.kill.WriteAt([]byte("1"), 0); err != nil {
		return false, err
	}
	if err := s.Thaw(); err != nil {
		return true, err
	}
	wait, cancel := context.WithTimeout(context.WithoutCancel(ctx), applyWait)
	defer cancel()
	return true, s.waitEmpty(wait)
}

func verifyLegacyPaneScope(dir *os.File, verify func([]int) bool) error {
	stat, err := readScopeFile(dir, "cgroup.stat")
	if err != nil || !strings.HasPrefix(stat, "nr_descendants 0\n") {
		return errors.New("invalid legacy pane scope descendants")
	}
	raw, err := readScopeFile(dir, "cgroup.procs")
	if err != nil {
		return err
	}
	var pids []int
	for _, entry := range strings.Fields(raw) {
		pid, err := strconv.Atoi(entry)
		if err != nil || pid <= 0 {
			return errors.New("invalid legacy pane scope process")
		}
		pids = append(pids, pid)
	}
	if !verify(pids) {
		return errors.New("legacy pane scope membership changed")
	}
	return nil
}
