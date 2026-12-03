package claude

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeReportedFilesRemainProgressWithoutCompletionEvidence(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	records := fixture.ReportRecords(binding, prompt)
	records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "prompt", "isCompactSummary": true, "message": map[string]string{"content": "internal compacted history"}})
	fixture.WriteReportRecords(t, path, records)
	progress := ClaudeReportedProgress(binding, "prompt", record.Hash(prompt), launch)
	if progress == nil || progress.Summary != "[Page](index.html) and `shot.png`" || progress.Directory != filepath.Join(binding.Directory, "page") || progress.SourceDigest == "" {
		t.Fatalf("bound report missing: %+v", progress)
	}
	cached := ClaudeReportedProgress(binding, "prompt", record.Hash(prompt), launch)
	if cached == nil || *cached != *progress {
		t.Fatal("stable transcript progress was not retained")
	}
	if _, err := os.Stat(filepath.Join(launch, "result.json")); !os.IsNotExist(err) {
		t.Fatal("report created completion evidence")
	}
}

func TestClaudeReportedProgressRejectsForeignOrAmbiguousEvidence(t *testing.T) {
	for _, mode := range []string{"foreign provider", "wrong prompt", "later user", "outside directory", "sidechain", "no final response", "malformed", "writable transcript"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, launch, prompt := fixture.ReportFixture(t)
			records := fixture.ReportRecords(binding, prompt)
			switch mode {
			case "foreign provider":
				records[1]["sessionId"] = "another-provider"
			case "wrong prompt":
				records[0]["promptId"] = "other"
			case "later user":
				records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "new", "message": map[string]string{"content": "A separate request"}})
			case "outside directory":
				records[1]["cwd"] = t.TempDir()
			case "sidechain":
				records[1]["isSidechain"] = true
			case "no final response":
				records[1]["message"].(map[string]any)["stop_reason"] = "tool_use"
			}
			fixture.WriteReportRecords(t, path, records)
			if mode == "malformed" {
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "writable transcript" {
				if err := os.Chmod(path, 0666); err != nil {
					t.Fatal(err)
				}
			}
			if got := ClaudeReportedProgress(binding, "prompt", record.Hash(prompt), launch); got != nil {
				t.Fatalf("unsafe report: %+v", got)
			}
		})
	}
}

func TestClaudeReportCacheIsInvalidatedByNewUserInput(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	records := fixture.ReportRecords(binding, prompt)
	fixture.WriteReportRecords(t, path, records)
	if ClaudeReportedProgress(binding, "prompt", record.Hash(prompt), launch) == nil {
		t.Fatal("initial report missing")
	}
	records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "new", "message": map[string]string{"content": "Independent work"}})
	fixture.WriteReportRecords(t, path, records)
	if ClaudeReportedProgress(binding, "prompt", record.Hash(prompt), launch) != nil {
		t.Fatal("cached report leaked into a later user request")
	}
}

func TestClaudeRecoveryAcceptsOnlyVerifiedIdleExit(t *testing.T) {
	for _, mode := range []string{"exit", "partial", "wrong prompt", "foreign directory", "later work"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, launch, prompt := fixture.ReportFixture(t)
			records := fixture.ReportRecords(binding, prompt)
			exit := func(content string, meta bool) map[string]any {
				return map[string]any{
					"type": "user", "sessionId": binding.ProviderID, "promptId": "exit",
					"isMeta": meta, "cwd": filepath.Join(binding.Directory, "page"),
					"message": map[string]string{"content": content},
				}
			}
			records = append(records, exit(ClaudeLocalCommandCaveat, true),
				exit("<command-name>/exit</command-name>\n <command-message>exit</command-message>\n <command-args></command-args>", false),
				exit("<local-command-stdout>Bye!</local-command-stdout>", false))
			switch mode {
			case "partial":
				records = records[:len(records)-1]
			case "wrong prompt":
				records[len(records)-1]["promptId"] = "different"
			case "foreign directory":
				records[len(records)-1]["cwd"] = t.TempDir()
			case "later work":
				records = append(records, exit("Separate request", false))
			}
			fixture.WriteReportRecords(t, path, records)
			progress, _, _ := claudeReportWithExit(binding, "prompt", record.Hash(prompt), launch, true)
			if (progress != nil) != (mode == "exit") {
				t.Fatalf("recovery progress = %+v", progress)
			}
			if ClaudeReportedProgress(binding, "prompt", record.Hash(prompt), launch) != nil {
				t.Fatal("recovery report affected ordinary activity")
			}
		})
	}
}
