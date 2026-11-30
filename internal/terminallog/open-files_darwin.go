package terminallog

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func openLogSessions(ctx context.Context, dir string, known map[string]os.FileInfo) (map[string]bool, error) {
	paths := make([]string, 0, len(known))
	for name := range known {
		paths = append(paths, filepath.Join(dir, name))
	}
	open := make(map[string]bool)
	for len(paths) > 0 {
		n := min(128, len(paths))
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", append([]string{"-Fn", "--"}, paths[:n]...)...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		var exit *exec.ExitError
		if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0) {
			return nil, fmt.Errorf("check legacy terminal log writers: %w", err)
		}
		if stderr.Len() != 0 {
			return nil, fmt.Errorf("check legacy terminal log writers: %s", strings.TrimSpace(stderr.String()))
		}
		for _, line := range strings.Split(string(out), "\n") {
			if path, ok := strings.CutPrefix(line, "n"); ok {
				open[logSession(filepath.Base(path))] = true
			}
		}
		paths = paths[n:]
	}
	return open, nil
}
