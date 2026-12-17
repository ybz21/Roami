package worktree

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
)

// Process-wide slot shared across all Service instances so heavy history scans never stack.
var heavyMergeSlots = make(chan struct{}, 1)

// Upper bound on target commits scanned for combined squash patch-id matching.
// Protects against multi-month stale branches locking the process-wide slot on huge histories.
var maxCombinedSquashScanCommits = 1000

func acquireHeavyMergeSlot(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case heavyMergeSlots <- struct{}{}:
		return func() { <-heavyMergeSlots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func withHeavyMergeSlot(ctx context.Context, fn func() error) error {
	release, err := acquireHeavyMergeSlot(ctx)
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

// Multi-commit squashes preserve the combined patch, not each original commit's patch-id.
func detectCombinedSquash(ctx context.Context, w *Worktree, target string) (string, bool, error) {
	if w.CommittedAhead < 2 || w.Behind == 0 || w.AheadUnique == 0 {
		return "", false, nil
	}
	headRef := w.Head
	if headRef == "" {
		headRef = "HEAD"
	}
	base, err := git(ctx, w.Path, "merge-base", headRef, target)
	if err != nil {
		if ctx.Err() != nil {
			return "", false, ctx.Err()
		}
		return "", false, errf("GIT_ERROR", "merge-base: %s", base)
	}
	if strings.Contains(base, "\n") {
		return "", false, nil
	}
	options := []string{
		"--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--no-relative",
		"--full-index", "--binary", "--src-prefix=a/", "--dst-prefix=b/",
		"--diff-algorithm=myers", "--unified=3", "--inter-hunk-context=0",
	}
	combined, err := patchIDs(ctx, w.Path, append(append([]string{"diff"}, options...), base, headRef, "--")...)
	if err != nil {
		return "", false, err
	}
	if len(combined) != 1 {
		return "", false, nil
	}
	logArgs := []string{"log", "--no-merges", "--format=commit %H", "-p"}
	if maxCombinedSquashScanCommits > 0 {
		logArgs = append(logArgs, "--max-count="+strconv.Itoa(maxCombinedSquashScanCommits))
	}
	// Search only target commits since divergence; later unrelated commits need not match HEAD's tree.
	landed, err := patchIDs(ctx, w.Path, append(append(logArgs, options...), base+".."+target, "--")...)
	if err != nil {
		return "", false, err
	}
	for _, id := range landed {
		if id == combined[0] {
			w.AheadUnique = 0
			return "squash", true, nil
		}
	}
	return "", false, nil
}

// Stream patches into Git so large target histories do not accumulate diff text in memory.
func patchIDs(ctx context.Context, path string, args ...string) ([]string, error) {
	producer := exec.CommandContext(ctx, "git", append([]string{"-C", path}, args...)...)
	producer.Env = append(scrubGitEnv(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	patches, err := producer.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer patches.Close()
	consumer := exec.CommandContext(ctx, "git", "-C", path, "patch-id", "--stable")
	consumer.Env = producer.Env
	consumer.Stdin = patches
	if err := producer.Start(); err != nil {
		return nil, err
	}
	out, consumerErr := consumer.Output()
	// A failed consumer must unblock the producer before waiting for it.
	patches.Close()
	producerErr := producer.Wait()
	if consumerErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, consumerErr
	}
	if producerErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, producerErr
	}
	var ids []string
	for _, line := range strings.Split(string(out), "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			ids = append(ids, fields[0])
		}
	}
	return ids, nil
}
