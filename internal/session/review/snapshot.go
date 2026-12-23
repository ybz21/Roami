package sessionreview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/session/store"
)

var (
	ErrNoChanges       = errors.New("no workspace changes to review")
	ErrAlreadyReviewed = errors.New("this workspace version was already reviewed")
)

func git(ctx context.Context, directory string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = directory
	cmd.Env = gitcontext.ForDirectory(os.Environ())
	return cmd
}

func Baseline(ctx context.Context, directory string) (string, error) {
	out, err := git(ctx, directory, "rev-parse", "--verify", "HEAD^{commit}").Output()
	return strings.TrimSpace(string(out)), err
}

// ChildWorktrees returns distinct worktree directories of direct child sessions
// (excluding the review session itself) so commits made in forked PR sessions are seen.
func ChildWorktrees(rt runtime.Runtime, author, authorDir string) []string {
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	seen := map[string]bool{}
	if authorDir != "" {
		seen[filepath.Clean(authorDir)] = true
	}
	var dirs []string
	for _, row := range meta.Lineage() {
		if row.Parent != author || row.CreatedBy == "review" {
			continue
		}
		dir := strings.TrimSpace(row.Home)
		if dir == "" {
			dir = strings.TrimSpace(row.InitialCwd)
		}
		if dir == "" {
			continue
		}
		clean := filepath.Clean(dir)
		if seen[clean] {
			continue
		}
		if info, err := os.Stat(clean); err == nil && info.IsDir() {
			seen[clean] = true
			dirs = append(dirs, clean)
		}
	}
	sort.Strings(dirs)
	return dirs
}

func writeDirDiff(ctx context.Context, directory, base string, w io.Writer) error {
	files, err := git(ctx, directory, "ls-files", "-z", "--others", "--exclude-standard", "--").Output()
	if err != nil {
		return err
	}
	cmd := git(ctx, directory, "diff", "--binary", "--no-ext-diff", "--no-textconv", base, "--")
	cmd.Stdout = w
	if err := cmd.Run(); err != nil {
		return err
	}
	for _, raw := range bytes.Split(files, []byte{0}) {
		if len(raw) == 0 {
			continue
		}
		cmd := git(ctx, directory, "diff", "--no-index", "--binary", "--no-ext-diff", "--no-textconv", "--", os.DevNull, string(raw))
		cmd.Stdout = w
		var status *exec.ExitError
		if err := cmd.Run(); err != nil && (!errors.As(err, &status) || status.ExitCode() != 1) {
			return err
		}
	}
	return nil
}

func writePatch(ctx context.Context, p Pair, childDirs []string, w io.Writer) error {
	if err := writeDirDiff(ctx, p.Directory, p.Base, w); err != nil {
		return err
	}
	for _, dir := range childDirs {
		if err := git(ctx, dir, "rev-parse", "--verify", p.Base+"^{commit}").Run(); err != nil {
			continue
		}
		var buf bytes.Buffer
		if err := writeDirDiff(ctx, dir, p.Base, &buf); err != nil || buf.Len() == 0 {
			continue
		}
		if _, err := fmt.Fprintf(w, "\n# child-worktree: %s\n", filepath.Base(dir)); err != nil {
			return err
		}
		if _, err := w.Write(buf.Bytes()); err != nil {
			return err
		}
	}
	return nil
}

var emptyPatchDigest = sha256.Sum256(nil)

func patchVersion(sum []byte) string {
	if bytes.Equal(sum, emptyPatchDigest[:]) {
		return ""
	}
	return fmt.Sprintf("%x", sum)
}

func WorkspaceVersion(ctx context.Context, p Pair, childDirs []string) (string, error) {
	digest := sha256.New()
	if err := writePatch(ctx, p, childDirs, digest); err != nil {
		return "", err
	}
	return patchVersion(digest.Sum(nil)), nil
}

func (s *Store) Snapshot(ctx context.Context, p Pair, childDirs []string, round int, allowReviewed bool) (string, error) {
	digest := sha256.New()
	var version string
	name := filepath.Base(s.SnapshotPath(p.Author.Session, round))
	err := replaceFile(s.ownerDir(p.Author.Session), name, func(f *os.File) error {
		if err := writePatch(ctx, p, childDirs, io.MultiWriter(f, digest)); err != nil {
			return err
		}
		version = patchVersion(digest.Sum(nil))
		if version == "" {
			return ErrNoChanges
		}
		if !allowReviewed && p.Reviewed(version) {
			return ErrAlreadyReviewed
		}
		return f.Chmod(0400)
	})
	if err != nil {
		return "", err
	}
	return version, nil
}

func (s *Store) SnapshotPath(author string, round int) string {
	return filepath.Join(s.ownerDir(author), fmt.Sprintf("round-%d.diff", round))
}
