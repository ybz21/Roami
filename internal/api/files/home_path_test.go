package files

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestResolveHomePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"~", home},
		{"~/", home},
		{"~/.gemini/antigravity-cli/plans-dark.png", filepath.Join(home, ".gemini", "antigravity-cli", "plans-dark.png")},
		{"~/a/../b", filepath.Join(home, "b")},
		{"~/..", filepath.Dir(home)},
		{"~other/file", filepath.Clean("~other/file")},
		{"/tmp/example", filepath.Clean("/tmp/example")},
	}
	for _, tc := range cases {
		if got := resolveHomePath(tc.raw); got != tc.want {
			t.Errorf("resolveHomePath(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestFilesHandlersExpandTilde(t *testing.T) {
	gin.SetMode(gin.TestMode)
	home := t.TempDir()
	t.Setenv("HOME", home)

	shots := filepath.Join(home, ".gemini", "antigravity-cli", "scratch", "plans-shots")
	if err := os.MkdirAll(shots, 0o755); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(shots, "plans-dark.png")
	if err := os.WriteFile(img, []byte("PNGDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(shots, "notes.txt")
	if err := os.WriteFile(note, []byte("hello tilde"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.GET("/files", Files)
	r.GET("/fs", FS)
	r.GET("/file", File)
	r.GET("/file/stat", FileStat)
	r.GET("/file/raw", FileRaw)
	r.GET("/file/search", FileSearch)
	r.POST("/file/copy", FileCopy)
	r.GET("/api/file/*rest", FilePath)

	t.Run("stat tilde file returns canonical absolute path", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/file/stat?path="+url.QueryEscape("~/.gemini/antigravity-cli/scratch/plans-shots/plans-dark.png"), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Data fileStatData `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.Path != img || resp.Data.Dir || resp.Data.Name != "plans-dark.png" {
			t.Fatalf("unexpected stat: %+v", resp.Data)
		}
	})

	t.Run("list tilde directory", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/files?path="+url.QueryEscape("~/.gemini/antigravity-cli/scratch/plans-shots"), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Data struct {
				Path    string      `json:"path"`
				Entries []fileEntry `json:"entries"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.Path != shots || len(resp.Data.Entries) != 2 {
			t.Fatalf("unexpected listing: %+v", resp.Data)
		}
	})

	t.Run("fs lists tilde directory", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/fs?path="+url.QueryEscape("~"), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Data struct {
				Path string `json:"path"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.Path != home {
			t.Fatalf("want %q, got %q", home, resp.Data.Path)
		}
	})

	t.Run("read and raw serve tilde file", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/file?path="+url.QueryEscape("~/.gemini/antigravity-cli/scratch/plans-shots/notes.txt"), nil))
		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Data struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if resp.Data.Path != note || resp.Data.Content != "hello tilde" {
			t.Fatalf("unexpected file response: %+v", resp.Data)
		}

		raw := httptest.NewRecorder()
		r.ServeHTTP(raw, httptest.NewRequest(http.MethodGet, "/file/raw?path="+url.QueryEscape("~/.gemini/antigravity-cli/scratch/plans-shots/plans-dark.png"), nil))
		if raw.Code != http.StatusOK || raw.Body.String() != "PNGDATA" {
			t.Fatalf("unexpected raw response: %d %q", raw.Code, raw.Body.String())
		}
	})

	t.Run("legacy /api/file tilde link", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/file/~/.gemini/antigravity-cli/scratch/plans-shots/plans-dark.png", nil))
		if w.Code != http.StatusOK || w.Body.String() != "PNGDATA" {
			t.Fatalf("unexpected /api/file tilde response: %d %q", w.Code, w.Body.String())
		}
	})

	t.Run("search and copy with tilde target", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/file/search?dir="+url.QueryEscape("~/.gemini")+"&q=plans-dark", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Data struct {
				Results []struct {
					Path string `json:"path"`
				} `json:"results"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if len(resp.Data.Results) != 1 || resp.Data.Results[0].Path != img {
			t.Fatalf("unexpected search results: %+v", resp.Data.Results)
		}

		cp := postJSON(t, r, "/file/copy", gin.H{
			"path":   "~/.gemini/antigravity-cli/scratch/plans-shots/notes.txt",
			"target": "~/copied-notes.txt",
		})
		if cp.Code != http.StatusOK {
			t.Fatalf("want 200, got %d: %s", cp.Code, cp.Body.String())
		}
		if got, err := os.ReadFile(filepath.Join(home, "copied-notes.txt")); err != nil || string(got) != "hello tilde" {
			t.Fatalf("copied file mismatch: %q, %v", got, err)
		}
	})

	t.Run("unknown user tilde is rejected", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/file/stat?path="+url.QueryEscape("~other/file"), nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("want 400, got %d: %s", w.Code, w.Body.String())
		}
	})
}
