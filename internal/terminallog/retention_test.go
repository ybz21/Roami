package terminallog

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWritersRollLatestOutputAcrossPanesAndReopen(t *testing.T) {
	dir := t.TempDir()
	const session = "2026-1120-1000-000a"
	path := filepath.Join(dir, session+".log")
	store := &Writers{Dir: dir}
	first := openWriter(t, store, session, 8)
	second := openWriter(t, store, session, 8)
	write(t, first, "1234")
	first.Close()
	write(t, second, "5678ABCDEFGHlatest")
	second.Close()

	assertFile := func(path, want string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil || string(b) != want {
			t.Fatalf("%s = %q, %v, want %q", filepath.Base(path), b, err, want)
		}
	}
	assertFile(path, "latest")
	assertFile(path+".1", "ABCDEFGH")
	reopened := openWriter(t, &Writers{Dir: dir}, session, 4)
	write(t, reopened, "NEXT")
	reopened.Close()
	assertFile(path, "NEXT")
	assertFile(path+".1", "test")
	if data, err := Tail(path, 5); err != nil || string(data) != "testNEXT" {
		t.Fatalf("tail after reopening with lower limit = %q, %v", data, err)
	}
}

func TestPruneSkipsOpenLogsAndReaders(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("kernel lease verification is unavailable")
	}
	dir := t.TempDir()
	const session = "2026-1120-1000-000a"
	path := filepath.Join(dir, session+".log")
	rotated := path + ".1"
	now := time.Now().Truncate(time.Second)
	old := now.Add(-4 * 24 * time.Hour)
	life := Lifetime{Created: old.Add(-time.Hour), Ended: old.Add(time.Hour)}
	lookup := func(_ context.Context, s string) (Lifetime, error) {
		if s != session {
			t.Fatalf("unexpected session %q", s)
		}
		return life, nil
	}
	sweep := func(want int) {
		t.Helper()
		n, err := Prune(context.Background(), dir, now.Add(-72*time.Hour), lookup)
		if err != nil || n != want {
			t.Fatalf("prune = %d, %v, want %d", n, err, want)
		}
	}
	w := openWriter(t, &Writers{Dir: dir}, session, 50)
	write(t, w, "current segment")
	if err := os.WriteFile(rotated, []byte("old segment"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, rotated} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	sweep(0)
	w.Close()
	legacy, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	sweep(0)
	legacy.Close()
	reader, err := os.Open(rotated)
	if err != nil {
		t.Fatal(err)
	}
	sweep(0)
	if b, err := io.ReadAll(reader); err != nil || string(b) != "old segment" {
		t.Fatalf("legacy read = %q, %v", b, err)
	}
	reader.Close()
	sweep(2)
	sweep(0)
	for _, p := range []string{path, rotated} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expired path %s: %v", p, err)
		}
	}
}

func TestPruneRevalidatesFileAfterLookup(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("kernel lease verification is unavailable")
	}
	dir := t.TempDir()
	const session = "2026-1120-1000-000b"
	path := filepath.Join(dir, session+".log")
	now := time.Now().Truncate(time.Second)
	old := now.Add(-96 * time.Hour)
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	n, err := Prune(context.Background(), dir, now.Add(-72*time.Hour), func(context.Context, string) (Lifetime, error) {
		if err := os.Rename(path, filepath.Join(dir, "previous")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
			t.Fatal(err)
		}
		return Lifetime{Created: old.Add(-time.Hour), Ended: old.Add(time.Hour)}, nil
	})
	if n != 0 || err != nil {
		t.Fatalf("prune = %d, %v", n, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "replacement" {
		t.Fatalf("replacement = %q, %v", b, err)
	}
}

func TestRunSweepsOnStartupAndNextTick(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := make(chan time.Time)
	done := make(chan struct{})
	count := make(chan struct{}, 2)
	go func() {
		defer close(done)
		Run(ctx, ticks, func(context.Context) { count <- struct{}{} })
	}()
	wait := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("cleanup did not finish")
		}
	}
	wait(count)
	ticks <- time.Now()
	wait(count)
	cancel()
	wait(done)
}

func openWriter(t *testing.T, store *Writers, session string, max int64) io.WriteCloser {
	t.Helper()
	w, err := store.Open(session, max)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func write(t *testing.T, w io.Writer, data string) {
	t.Helper()
	if n, err := io.Copy(w, strings.NewReader(data)); err != nil || n != int64(len(data)) {
		t.Fatalf("write length = %d, %v", n, err)
	}
}

func TestTailKeepsReadableCurrentSegmentWithUnknownArchive(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.log")
	if err := os.WriteFile(path, []byte("latest\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".1", 0700); err != nil {
		t.Fatal(err)
	}
	b, err := Tail(path, 3)
	if err != nil || string(b) != "latest\n" {
		t.Fatalf("tail with unknown archive = %q, %v", b, err)
	}
}

func TestRotationKeepsPinnedSymlinkTargetAfterRebind(t *testing.T) {
	parent := t.TempDir()
	original, replacement := t.TempDir(), t.TempDir()
	alias := filepath.Join(parent, "logs")
	if err := os.Symlink(original, alias); err != nil {
		t.Fatal(err)
	}
	const session = "2026-1120-1000-000a"
	name := session + ".log"
	for _, suffix := range []string{"", ".1"} {
		if err := os.WriteFile(filepath.Join(replacement, name+suffix), []byte("other instance"+suffix), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := openWriter(t, &Writers{Dir: alias}, session, 8)
	write(t, w, "previous")
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(replacement, alias); err != nil {
		t.Fatal(err)
	}
	write(t, w, "latest")
	w.Close()
	paths := map[string]string{
		filepath.Join(original, name):         "latest",
		filepath.Join(original, name+".1"):    "previous",
		filepath.Join(replacement, name):      "other instance",
		filepath.Join(replacement, name+".1"): "other instance.1",
	}
	for path, want := range paths {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatalf("log at %s = %q, %v, want %q", path, b, err, want)
		}
	}
}

func TestTailWaitsForRotationPair(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.log")
	store := &Writers{Dir: dir}
	writer := openWriter(t, store, "session", 8)
	write(t, writer, "before\n")
	root, err := openLogDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	release, err := root.guard(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".1"); err != nil {
		release()
		t.Fatal(err)
	}
	started := make(chan struct{})
	result := make(chan string, 1)
	go func() {
		close(started)
		b, err := Tail(path, 4)
		if err != nil {
			result <- err.Error()
			return
		}
		result <- string(b)
	}()
	<-started
	select {
	case got := <-result:
		release()
		t.Fatalf("tail returned before the pair was published: %q", got)
	case <-time.After(30 * time.Millisecond):
	}
	err = os.WriteFile(path, []byte("after\n"), 0600)
	release()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-result:
		if got != "before\nafter\n" {
			t.Fatalf("tail = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("tail did not reopen after rotation")
	}
}

func TestLegacyTailRetriesFirstRotation(t *testing.T) {
	const name = "session.log"
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := openLogDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if release, err := d.readGuard(); release != nil || err != nil {
		if release != nil {
			release()
		}
		t.Fatalf("unexpected guard in legacy directory: %v", err)
	}
	oldCurrent, err := d.openSegment(name)
	if err != nil {
		t.Fatal(err)
	}
	defer oldCurrent.Close()
	writer := openWriter(t, &Writers{Dir: dir}, "session", 7)
	write(t, writer, "after\n")
	archive, err := d.openSegment(name + ".1")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if first, _ := oldCurrent.Stat(); first == nil {
		t.Fatal("missing old current descriptor")
	} else if second, _ := archive.Stat(); second == nil || !os.SameFile(first, second) {
		t.Fatal("fixture did not open the same old log twice")
	}
	current, previous, err := d.checkLegacyTailPair(name, oldCurrent, archive, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer current.Close()
	defer previous.Close()
	for file, want := range map[*os.File]string{current: "after\n", previous: "before\n"} {
		got, err := io.ReadAll(file)
		if err != nil || string(got) != want {
			t.Fatalf("snapshot = %q, %v; want %q", got, err, want)
		}
	}
}
