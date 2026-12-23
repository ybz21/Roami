package embedded

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureUnpopulatedReturnsEmpty(t *testing.T) {
	base := t.TempDir()
	if got := EnsureTermBinary(base); got != "" {
		t.Fatalf("expected empty term binary in dev tree, got %q", got)
	}
	if got := EnsureAgentRuntime(base); got != "" {
		t.Fatalf("expected empty agent runtime in dev tree, got %q", got)
	}
}

func TestEnsureTermBytesExtractsAndReuses(t *testing.T) {
	base := t.TempDir()
	payload := []byte("#!/bin/sh\necho ok\n")

	first := ensureTermBytes(base, "roami-term", payload)
	if first == "" {
		t.Fatal("expected extracted roami-term path")
	}
	info, err := os.Stat(first)
	if err != nil {
		t.Fatalf("stat extracted binary: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("expected executable permission, got %o", info.Mode().Perm())
	}
	gotBytes, err := os.ReadFile(first)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("unexpected payload: %q err=%v", gotBytes, err)
	}

	second := ensureTermBytes(base, "roami-term", payload)
	if second != first {
		t.Fatalf("expected idempotent path %q, got %q", first, second)
	}

	upgraded := ensureTermBytes(base, "roami-term", []byte("#!/bin/sh\necho v2\n"))
	if upgraded == "" || upgraded == first {
		t.Fatalf("expected new hash directory for upgraded binary, got %q (same as %q)", upgraded, first)
	}
	if _, err := os.Stat(filepath.Dir(first)); !os.IsNotExist(err) {
		t.Fatalf("expected stale term dir %q to be pruned, stat err=%v", filepath.Dir(first), err)
	}
}

func TestEnsureAgentRuntimeBytesExtractsAndReuses(t *testing.T) {
	archive := buildTestTarGz(t, map[string]string{
		"pyproject.toml":       "[project]\nname = \"roami-agent\"\n",
		"requirements.txt":     "roami-agent==0.1.0\n",
		"wheels/dummy-0.1.whl": "wheel-bytes",
	})
	base := t.TempDir()

	dir := ensureAgentRuntimeBytes(base, archive)
	if dir == "" {
		t.Fatal("expected extracted runtime directory")
	}
	if _, err := os.Stat(filepath.Join(dir, ".ok")); err != nil {
		t.Fatalf("expected .ok stamp: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(dir, "wheels", "dummy-0.1.whl"))
	if err != nil || string(got) != "wheel-bytes" {
		t.Fatalf("unexpected extracted wheel: %q err=%v", got, err)
	}
	if second := ensureAgentRuntimeBytes(base, archive); second != dir {
		t.Fatalf("expected idempotent dir %q, got %q", dir, second)
	}

	archiveV2 := buildTestTarGz(t, map[string]string{
		"pyproject.toml":       "[project]\nname = \"roami-agent\"\n",
		"requirements.txt":     "roami-agent==0.2.0\n",
		"wheels/dummy-0.2.whl": "wheel-v2",
	})
	dirV2 := ensureAgentRuntimeBytes(base, archiveV2)
	if dirV2 == "" || dirV2 == dir {
		t.Fatalf("expected new runtime dir for v2, got %q", dirV2)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected stale runtime dir %q to be pruned, stat err=%v", dir, err)
	}
}

func TestExtractTarGzRejectsTraversal(t *testing.T) {
	archive := buildTestTarGz(t, map[string]string{
		"../escape.txt": "bad",
	})
	if err := extractTarGz(archive, t.TempDir()); err == nil {
		t.Fatal("expected traversal archive to fail")
	}
}

func buildTestTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeReg,
			Mode:     0o644,
			Size:     int64(len(body)),
		}); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}
