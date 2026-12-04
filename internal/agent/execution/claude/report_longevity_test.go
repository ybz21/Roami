package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeReportAndRecoveryOver70MiB(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	padding := []byte(`{"type":"file-history-snapshot","padding":"` + strings.Repeat("x", 1<<20) + "\"}\n")
	for i := 0; i < 70; i++ {
		if _, err := file.Write(padding); err != nil {
			t.Fatal(err)
		}
	}
	encoder := json.NewEncoder(file)
	tool := classifierRecords(binding, prompt)
	tool[0]["timestamp"] = "2026-11-19T04:57:00Z"
	if err := encoder.Encode(tool[0]); err != nil {
		t.Fatal(err)
	}
	if err := encoder.Encode(tool[1]); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	hash := record.Hash(prompt)
	cache := filepath.Join(launch, "reported-progress.json")
	if progress, diagnostic, activity := ClaudeReport(binding, "prompt", hash, launch); progress != nil || diagnostic != nil || activity != nil {
		t.Fatal("an open tool call reported an outcome")
	}
	var checkpoint claudeReportSnapshot
	if err := journal.Read(cache, &checkpoint); err != nil || checkpoint.Offset <= 70<<20 {
		t.Fatalf("long transcript checkpoint offset=%d err=%v", checkpoint.Offset, err)
	}

	raw, err := json.Marshal(tool[2])
	if err != nil {
		t.Fatal(err)
	}
	final := fixture.ReportRecords(binding, prompt)[1]
	final["message"].(map[string]any)["content"] = "完成"
	out, err := json.Marshal(final)
	if err != nil {
		t.Fatal(err)
	}
	split := bytes.Index(out, []byte("完")) + 1
	appendReportBytes(t, path, append(append(raw, '\n'), out[:split]...))
	if progress, diagnostic, activity := ClaudeReport(binding, "prompt", hash, launch); progress != nil || diagnostic != nil || activity != nil {
		t.Fatal("a partial UTF-8 record produced evidence")
	}
	var partialCheckpoint claudeReportSnapshot
	if err := journal.Read(cache, &partialCheckpoint); err != nil || partialCheckpoint.Offset != checkpoint.Offset+int64(len(raw))+1 {
		t.Fatalf("partial read advanced past the last newline: %+v (%v)", partialCheckpoint, err)
	}

	appendReportBytes(t, path, append(out[split:], '\n'))
	progress, diagnostic, activity := ClaudeReport(binding, "prompt", hash, launch)
	if progress == nil || progress.Summary != "完成" || diagnostic == nil || activity == nil ||
		activity.PendingTools != 0 || activity.ConsecutiveClassifierErrors != 1 {
		t.Fatalf("report after 70 MiB: %+v %+v %+v", progress, diagnostic, activity)
	}
	actual, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	_, err = io.Copy(digest, actual)
	_ = actual.Close()
	if err != nil || progress.SourceDigest != hex.EncodeToString(digest.Sum(nil)) || activity.SourceDigest != progress.SourceDigest {
		t.Fatal("incorrect incremental transcript digest")
	}
	checked, _, _ := claudeReportWithExit(binding, "prompt", hash, launch, false)
	if checked == nil || checked.SourceDigest != progress.SourceDigest {
		t.Fatalf("full recovery proof disagrees: %+v", checked)
	}
	since, err := time.Parse(time.RFC3339, "2026-11-19T04:56:00Z")
	if err != nil || OwnedClaudePromptTurn(binding, hash, since.UnixMilli(), false) != "prompt" {
		t.Fatal("recovery failed to locate the owned prompt after 70 MiB")
	}
}

func TestClaudeReportCheckpointDiscardsRewrittenOrRotatedTranscript(t *testing.T) {
	for _, mode := range []string{"rewrite", "truncate", "rotate", "overlong line"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, launch, prompt := fixture.ReportFixture(t)
			fixture.WriteReportRecords(t, path, fixture.ReportRecords(binding, prompt))
			hash := record.Hash(prompt)
			if ClaudeReportedProgress(binding, "prompt", hash, launch) == nil {
				t.Fatal("missing initial report")
			}
			switch mode {
			case "rewrite":
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				raw = bytes.Replace(raw, []byte(`"promptId":"prompt"`), []byte(`"promptId":"change"`), 1)
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			case "truncate":
				if err := os.Truncate(path, 0); err != nil {
					t.Fatal(err)
				}
			case "overlong line":
				appendReportBytes(t, path, bytes.Repeat([]byte{'x'}, (64<<20)+1))
			case "rotate":
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
				fixture.WriteReportRecords(t, path, []map[string]any{{"type": "last-prompt"}})
			}
			if progress := ClaudeReportedProgress(binding, "prompt", hash, launch); progress != nil {
				t.Fatalf("stale report after %s: %+v", mode, progress)
			}
		})
	}
}

func appendReportBytes(t *testing.T, path string, content []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(content); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}
