package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAntigravityManagedAuthSupportsAPIKeyAndOAuth(t *testing.T) {
	t.Run("unconfigured", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("GEMINI_API_KEY", "")
		if AntigravityManagedConfigured() || AntigravityHasAPIKey() || AntigravityHasOAuthToken() || AntigravityUseAPIKey() {
			t.Fatal("unconfigured environment reported managed antigravity")
		}
		if !Describe(Get("antigravity")).Managed {
			t.Fatal("descriptor must advertise managed capability independent of runtime credentials")
		}
	})

	t.Run("api key only", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("GEMINI_API_KEY", "test-key")
		if !AntigravityManagedConfigured() || !AntigravityHasAPIKey() || AntigravityHasOAuthToken() || !AntigravityUseAPIKey() {
			t.Fatal("API key auth not detected")
		}
		if !Describe(Get("antigravity")).Managed {
			t.Fatal("descriptor reported managed=false with GEMINI_API_KEY")
		}
	})

	t.Run("default home oauth token", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("GEMINI_API_KEY", "")
		agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(agyDir, 0700); err != nil {
			t.Fatal(err)
		}
		tokenPath := filepath.Join(agyDir, "antigravity-oauth-token")
		if err := os.WriteFile(tokenPath, []byte("oauth-token-payload\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if !AntigravityManagedConfigured() || AntigravityHasAPIKey() || !AntigravityHasOAuthToken() || AntigravityUseAPIKey() {
			t.Fatal("OAuth token auth not detected or wrongly forced API key mode")
		}
		if !Describe(Get("antigravity")).Managed {
			t.Fatal("descriptor reported managed=false with OAuth token")
		}
	})

	t.Run("canonical symlinked home and ignored unsupported env", func(t *testing.T) {
		realHome := t.TempDir()
		linkParent := t.TempDir()
		linkHome := filepath.Join(linkParent, "home-link")
		if err := os.Symlink(realHome, linkHome); err != nil {
			t.Fatal(err)
		}
		ignored := t.TempDir()
		if err := os.WriteFile(filepath.Join(ignored, "antigravity-oauth-token"), []byte("ignored-token"), 0600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", linkHome)
		t.Setenv("ANTIGRAVITY_HOME", ignored)
		t.Setenv("GEMINI_API_KEY", "")

		gotUserHome, err := AntigravityUserHomeDir()
		if err != nil || gotUserHome != realHome {
			t.Fatalf("AntigravityUserHomeDir()=%q,%v want %q", gotUserHome, err, realHome)
		}
		wantHome := filepath.Join(realHome, ".gemini", "antigravity-cli")
		if got := AntigravityHomeDir(); got != wantHome {
			t.Fatalf("AntigravityHomeDir()=%q want %q", got, wantHome)
		}
		if AntigravityHasOAuthToken() {
			t.Fatal("unsupported ANTIGRAVITY_HOME env var must not be honored")
		}
		if err := os.MkdirAll(wantHome, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wantHome, "antigravity-oauth-token"), []byte("real-oauth"), 0600); err != nil {
			t.Fatal(err)
		}
		if !AntigravityHasOAuthToken() || !AntigravityManagedConfigured() {
			t.Fatal("symlinked HOME canonical OAuth token not detected")
		}
	})

	t.Run("empty or directory oauth token rejected", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("GEMINI_API_KEY", "")
		agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(agyDir, 0700); err != nil {
			t.Fatal(err)
		}
		tokenPath := filepath.Join(agyDir, "antigravity-oauth-token")
		if err := os.WriteFile(tokenPath, []byte("   \n"), 0600); err != nil {
			t.Fatal(err)
		}
		if AntigravityManagedConfigured() || AntigravityHasOAuthToken() {
			t.Fatal("whitespace-only OAuth token accepted")
		}
		_ = os.Remove(tokenPath)
		if err := os.Mkdir(tokenPath, 0700); err != nil {
			t.Fatal(err)
		}
		if AntigravityManagedConfigured() || AntigravityHasOAuthToken() {
			t.Fatal("directory OAuth token path accepted")
		}
	})
}

func TestValidAntigravityConversationID(t *testing.T) {
	valid := "a1b2c3d4-1234-5678-9abc-0123456789ab"
	if !ValidAntigravityConversationID(valid) {
		t.Fatalf("valid UUID rejected: %s", valid)
	}
	for _, invalid := range []string{"", "not-a-uuid", "A1B2C3D4-1234-5678-9ABC-0123456789AB", "ses_1234", "../etc/passwd"} {
		if ValidAntigravityConversationID(invalid) {
			t.Fatalf("invalid conversation ID accepted: %q", invalid)
		}
	}
}
