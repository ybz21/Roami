package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/prompts"
)

func TestAgentCapabilitiesCreatesEditableGuide(t *testing.T) {
	apitest.IsolateStorage(t, t.TempDir())
	path := filepath.Join(os.Getenv("ROAMI_HOME"), agentCapabilitiesFile)
	initial, err := ReadCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(initial, "roami agent capability") || !strings.Contains(initial, "roami chrome") || !strings.Contains(initial, "roami --help") {
		t.Fatalf("default guide missing capabilities: %q", initial)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("guide permissions: %v %v", info, err)
	}
	if err := os.WriteFile(path, []byte("我的自定义能力"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadCapabilities()
	if err != nil || got != "我的自定义能力" {
		t.Fatalf("custom guide overwritten: %q %v", got, err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/agent/capabilities", (&Handler{}).AgentCapabilities)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/agent/capabilities", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "我的自定义能力") {
		t.Fatalf("GET guide: %d %s", w.Code, w.Body.String())
	}
	var response struct {
		Data struct {
			Content        string `json:"content"`
			ExecutionGuide string `json:"executionGuide"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	guide, err := prompts.Files.ReadFile("task-execution.md")
	if err != nil {
		t.Fatal(err)
	}
	if response.Data.Content != "我的自定义能力" || !strings.Contains(response.Data.ExecutionGuide, strings.TrimSpace(string(guide))) || !strings.Contains(response.Data.ExecutionGuide, "本次是用户直接打开的工作会话") {
		t.Fatal("canonical execution and artifact guide must survive custom capabilities")
	}
	if !strings.Contains(response.Data.ExecutionGuide, "推送任务分支并创建 PR") || !strings.Contains(response.Data.ExecutionGuide, "无改动不空提交") {
		t.Fatal("Git task delivery must include commit and PR while preserving read-only tasks")
	}
	if !strings.Contains(response.Data.ExecutionGuide, "文件型工作直接交付文件及核验凭证") {
		t.Fatal("file tasks must have a deliverable without a Git workflow")
	}
}

func TestAgentCapabilitiesUpgradesShippedGuides(t *testing.T) {
	want, err := prompts.Files.ReadFile(agentCapabilitiesFile)
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("testdata/agent-capabilities/*.txt")
	if err != nil || len(files) != 11 {
		t.Fatalf("historical guides: %v %v", files, err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			apitest.IsolateStorage(t, t.TempDir())
			path := agentCapabilitiesPath()
			old, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, old, 0o600); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				got, err := ReadCapabilities()
				if err != nil || got != string(want) {
					t.Fatalf("read %d: guide not upgraded: %v", i, err)
				}
			}
			stored, err := os.ReadFile(path)
			if err != nil || string(stored) != string(want) {
				t.Fatalf("upgraded guide not saved: %v", err)
			}
			info, err := os.Stat(path)
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("upgraded guide permissions: %v %v", info, err)
			}
		})
	}
}

func TestAgentCapabilitiesPreservesEditedLegacyGuide(t *testing.T) {
	for _, file := range []string{"original.txt", "detailed-command-guide.txt"} {
		t.Run(file, func(t *testing.T) {
			apitest.IsolateStorage(t, t.TempDir())
			old, err := os.ReadFile("testdata/agent-capabilities/" + file)
			if err != nil {
				t.Fatal(err)
			}
			custom := string(old) + "\n我的项目专用说明\n"
			if err := os.WriteFile(agentCapabilitiesPath(), []byte(custom), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadCapabilities()
			if err != nil || got != custom {
				t.Fatalf("edited guide overwritten: %v", err)
			}
		})
	}
}
