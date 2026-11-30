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

// WithNativePaneScope keeps a newly limited scope alive while start forks into its cgroup FD.
func WithNativePaneScope(ctx context.Context, limits Limits, start func(fd int) error) error {
	binary, err := exec.LookPath("systemd-run")
	if err != nil {
		return err
	}
	if limits.Off() || !available() {
		return errors.New("dedicated memory scope unavailable")
	}
	controller := cgroupPath(os.Getpid())
	if !filepath.IsAbs(controller) || filepath.Clean(controller) != controller {
		return errors.New("controller cgroup unavailable")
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
		return err
	}
	var stderr bytes.Buffer
	keeper.Stderr = &stderr
	if err := keeper.Start(); err != nil {
		_ = input.Close()
		return err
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
			group, err := openNativePaneScope(ctx, pid, path, controller, unit)
			if err == nil {
				defer group.Close()
				if err := ctx.Err(); err != nil {
					return err
				}
				return start(int(group.Fd()))
			}
			lastErr = err
		}
		select {
		case <-done:
			if waitErr != nil {
				return fmt.Errorf("start native pane scope: %w: %s", waitErr, strings.TrimSpace(stderr.String()))
			}
			return errors.New("scope keeper exited before pane launch")
		case <-ctx.Done():
			if lastErr != nil {
				return lastErr
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func openNativePaneScope(ctx context.Context, pid int, path, controller, unit string) (*os.File, error) {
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
	return dir, nil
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
	fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	raw, err := io.ReadAll(file)
	return string(raw), err
}
