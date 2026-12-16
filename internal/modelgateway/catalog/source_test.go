package catalog

import (
	"errors"
	"strings"
	"testing"
)

func strPtr(v string) *string { return &v }

func TestOpenRouterFreeVariant(t *testing.T) {
	openRouter := ModelSource{BaseURL: OpenRouterBaseURL}
	if !openRouter.OpenRouterFreeVariant("meta-llama/llama-3:free") {
		t.Error("expected :free suffix to match")
	}
	if !openRouter.OpenRouterFreeVariant("openrouter/free") {
		t.Error("expected openrouter/free to match")
	}
	if openRouter.OpenRouterFreeVariant("openai/gpt-4o") {
		t.Error("paid model must not match")
	}
	if (ModelSource{BaseURL: OpenRouterBaseURL, PluginSourceID: "plugin-1"}).OpenRouterFreeVariant("openrouter/free") {
		t.Error("plugin source must not match")
	}
	if (ModelSource{BaseURL: "https://other.test/v1"}).OpenRouterFreeVariant("meta/m:free") {
		t.Error("non-openrouter base URL must not match")
	}
}

func TestNormalizeHTTPSource(t *testing.T) {
	base := ModelSource{
		ID:       "src-1",
		Name:     "Example",
		BaseURL:  "  https://api.example.test/v1///  ",
		Protocol: "openai-completions",
		AuthMode: "bearer",
		APIKey:   "sk-1",
	}
	got, err := NormalizeHTTPSource(base)
	if err != nil || got.BaseURL != "https://api.example.test/v1" {
		t.Fatalf("NormalizeHTTPSource = %+v, err=%v", got, err)
	}

	httpSrc := base
	httpSrc.BaseURL = "http://localhost:8080/v1/"
	httpSrc.Protocol = "anthropic-messages"
	httpSrc.AuthMode = "api_key"
	if got, err = NormalizeHTTPSource(httpSrc); err != nil || got.BaseURL != "http://localhost:8080/v1" {
		t.Fatalf("http source = %+v, err=%v", got, err)
	}

	skipTLS := base
	skipTLS.SkipTLSVerification = true
	if _, err = NormalizeHTTPSource(skipTLS); err != nil {
		t.Fatalf("https SkipTLSVerification rejected: %v", err)
	}

	orFree := ModelSource{
		ID:        "or-free",
		Connector: OpenRouterFreeConnector,
		Name:      "OpenRouter Free",
		BaseURL:   OpenRouterBaseURL + "/",
		Protocol:  "openai-completions",
		AuthMode:  "bearer",
	}
	if got, err = NormalizeHTTPSource(orFree); err != nil || got.BaseURL != OpenRouterBaseURL {
		t.Fatalf("OpenRouterFreeConnector = %+v, err=%v", got, err)
	}

	invalidCases := []struct {
		name   string
		mutate func(*ModelSource)
	}{
		{name: "bad ID", mutate: func(s *ModelSource) { s.ID = "-bad" }},
		{name: "blank name", mutate: func(s *ModelSource) { s.Name = "   " }},
		{name: "name over 200", mutate: func(s *ModelSource) { s.Name = strings.Repeat("n", 201) }},
		{name: "base URL over 2000", mutate: func(s *ModelSource) { s.BaseURL = "https://example.test/" + strings.Repeat("a", 2000) }},
		{name: "empty hostname", mutate: func(s *ModelSource) { s.BaseURL = "https:///v1" }},
		{name: "userinfo in URL", mutate: func(s *ModelSource) { s.BaseURL = "https://user:pass@example.test/v1" }},
		{name: "query string in URL", mutate: func(s *ModelSource) { s.BaseURL = "https://example.test/v1?x=1" }},
		{name: "fragment in URL", mutate: func(s *ModelSource) { s.BaseURL = "https://example.test/v1#frag" }},
		{name: "control char in name", mutate: func(s *ModelSource) { s.Name = "bad\nname" }},
		{name: "control char in apiKey", mutate: func(s *ModelSource) { s.APIKey = "bad\x00key" }},
		{name: "ftp scheme", mutate: func(s *ModelSource) { s.BaseURL = "ftp://example.test/v1" }},
		{name: "skipTLS on http", mutate: func(s *ModelSource) { s.BaseURL = "http://example.test/v1"; s.SkipTLSVerification = true }},
		{name: "invalid protocol", mutate: func(s *ModelSource) { s.Protocol = "grpc" }},
		{name: "invalid auth mode", mutate: func(s *ModelSource) { s.AuthMode = "basic" }},
		{name: "openrouter connector wrong URL", mutate: func(s *ModelSource) { s.Connector = OpenRouterFreeConnector }},
		{name: "openrouter connector wrong protocol", mutate: func(s *ModelSource) {
			s.Connector = OpenRouterFreeConnector
			s.BaseURL = OpenRouterBaseURL
			s.Protocol = "openai-responses"
		}},
		{name: "openrouter connector wrong auth", mutate: func(s *ModelSource) {
			s.Connector = OpenRouterFreeConnector
			s.BaseURL = OpenRouterBaseURL
			s.AuthMode = "api_key"
		}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			candidate := base
			tc.mutate(&candidate)
			if _, err := NormalizeHTTPSource(candidate); !errors.Is(err, ErrInvalid) {
				t.Fatalf("NormalizeHTTPSource = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestResolveCredentials(t *testing.T) {
	prev := ModelSource{
		BaseURL: "https://api.example.test/v1",
		APIKey:  "saved",
		Headers: map[string]string{"X-Team": "one"},
	}

	t.Run("inherits key and headers on same endpoint and strips derived flags", func(t *testing.T) {
		input := ModelSource{
			BaseURL:                 prev.BaseURL,
			HeaderNames:             []string{"stale"},
			HasKey:                  true,
			AccountRoutingAvailable: true,
		}
		got, err := ResolveCredentials(input, prev)
		if err != nil {
			t.Fatalf("ResolveCredentials: %v", err)
		}
		if got.APIKey != "saved" || got.Headers["X-Team"] != "one" {
			t.Fatalf("did not inherit credentials: %+v", got)
		}
		if got.HeaderNames != nil || got.HasKey || got.AccountRoutingAvailable {
			t.Fatalf("derived flags not cleared: %+v", got)
		}
	})

	t.Run("requires key when endpoint changes and previous had key", func(t *testing.T) {
		_, err := ResolveCredentials(ModelSource{BaseURL: "https://other.test/v1"}, prev)
		if err == nil || err.Error() != "MODEL_KEY_REQUIRED_FOR_ENDPOINT" {
			t.Fatalf("err = %v, want MODEL_KEY_REQUIRED_FOR_ENDPOINT", err)
		}
	})

	t.Run("allows empty key on endpoint change when previous had no key", func(t *testing.T) {
		got, err := ResolveCredentials(ModelSource{BaseURL: "https://other.test/v1"}, ModelSource{BaseURL: prev.BaseURL})
		if err != nil || got.APIKey != "" {
			t.Fatalf("got %+v, err=%v", got, err)
		}
	})

	t.Run("rejects oversized key", func(t *testing.T) {
		_, err := ResolveCredentials(ModelSource{BaseURL: prev.BaseURL, APIKey: strings.Repeat("k", 8193)}, ModelSource{})
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("err = %v, want ErrInvalid", err)
		}
	})

	t.Run("propagates header validation errors", func(t *testing.T) {
		_, err := ResolveCredentials(ModelSource{
			BaseURL: prev.BaseURL,
			APIKey:  "new",
			Headers: map[string]string{"Authorization": "bad"},
		}, prev)
		if err == nil || err.Error() != "INVALID_MODEL_SOURCE_HEADERS" {
			t.Fatalf("err = %v, want INVALID_MODEL_SOURCE_HEADERS", err)
		}
	})
}

func TestAssignSourceKeysAndSourceKeyValidation(t *testing.T) {
	t.Run("no-op when all sources already have valid keys", func(t *testing.T) {
		sources := []ModelSource{
			{ID: "s1", SourceKey: strPtr("key-1")},
			{ID: "s2", SourceKey: strPtr("key-2")},
		}
		if AssignSourceKeys(sources) {
			t.Fatal("AssignSourceKeys returned true when nothing changed")
		}
	})

	t.Run("reserves existing valid keys sanitizes invalid ones and resolves collisions", func(t *testing.T) {
		sources := []ModelSource{
			{ID: "a b"},
			{ID: "a-b"},
			{ID: "reserved-owner", SourceKey: strPtr("a-b")},
			{ID: "bad-key", SourceKey: strPtr("my key/1")},
			{ID: "symbols", SourceKey: strPtr("!!!")},
		}
		if !AssignSourceKeys(sources) {
			t.Fatal("AssignSourceKeys returned false")
		}
		want := []string{"a-b-2", "a-b-3", "a-b", "my-key-1", "source"}
		for i, w := range want {
			if sources[i].SourceKey == nil || *sources[i].SourceKey != w {
				t.Fatalf("source[%d] key = %v, want %q", i, sources[i].SourceKey, w)
			}
		}
	})

	t.Run("truncates overlong keys while preserving max length with collision suffix", func(t *testing.T) {
		longID := strings.Repeat("x", 170)
		sources := []ModelSource{
			{ID: longID},
			{ID: longID},
		}
		if !AssignSourceKeys(sources) {
			t.Fatal("AssignSourceKeys returned false")
		}
		k0, k1 := *sources[0].SourceKey, *sources[1].SourceKey
		if len(k0) != maxSourceKeyLength || len(k1) != maxSourceKeyLength || !strings.HasSuffix(k1, "-2") {
			t.Fatalf("unexpected truncated keys: len0=%d len1=%d tail1=%q", len(k0), len(k1), k1[len(k1)-4:])
		}
	})

	t.Run("NewSourcesHaveKeys distinguishes saved vs new sources", func(t *testing.T) {
		prev := []ModelSource{{ID: "existing"}}
		if !NewSourcesHaveKeys([]ModelSource{{ID: "existing"}, {ID: "fresh", SourceKey: strPtr("k")}}, prev) {
			t.Fatal("expected saved source without key + keyed new source to pass")
		}
		if NewSourcesHaveKeys([]ModelSource{{ID: "fresh"}}, prev) {
			t.Fatal("expected unkeyed new source to fail")
		}
	})

	t.Run("SourceKey contract", func(t *testing.T) {
		prev := strPtr("prev-key")
		got, err := SourceKey(nil, prev)
		if err != nil || got != prev {
			t.Fatalf("nil input = %v, %v", got, err)
		}
		if _, err := SourceKey(strPtr(""), prev); !errors.Is(err, ErrSourceKeyRequired) {
			t.Fatalf("empty input err = %v, want ErrSourceKeyRequired", err)
		}
		for _, bad := range []string{"bad key", "bad_key", strings.Repeat("a", 161)} {
			if _, err := SourceKey(strPtr(bad), prev); !errors.Is(err, ErrInvalidSourceKey) {
				t.Fatalf("SourceKey(%q) err = %v, want ErrInvalidSourceKey", bad, err)
			}
		}
		valid := strPtr(strings.Repeat("A", 160))
		if got, err := SourceKey(valid, prev); err != nil || got != valid {
			t.Fatalf("valid SourceKey = %v, %v", got, err)
		}
	})
}
