package catalog

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestModelSourcePublicRedactsSecretsAndSortsHeaders(t *testing.T) {
	src := ModelSource{
		ID:     "src-1",
		APIKey: "sk-1",
		Headers: map[string]string{
			"X-Zeta":  "2",
			"X-Alpha": "1",
		},
	}
	pub := src.Public()
	if !pub.HasKey || pub.APIKey != "" || pub.Headers != nil {
		t.Fatalf("Public leaked secret or raw headers: %+v", pub)
	}
	if !slices.Equal(pub.HeaderNames, []string{"X-Alpha", "X-Zeta"}) {
		t.Fatalf("HeaderNames = %v, want [X-Alpha X-Zeta]", pub.HeaderNames)
	}
	if src.APIKey != "sk-1" || len(src.Headers) != 2 {
		t.Fatalf("Public mutated original source: %+v", src)
	}

	noKey := (ModelSource{ID: "src-2"}).Public()
	if noKey.HasKey || len(noKey.HeaderNames) != 0 {
		t.Fatalf("empty source Public = %+v", noKey)
	}
}

func TestValidateSourceHeadersPreservationCanonicalizationAndLimits(t *testing.T) {
	prev := ModelSource{
		BaseURL: "https://api.example.test/v1",
		Headers: map[string]string{"X-Team": "alpha", "X-Region": "us"},
	}

	t.Run("nil headers preserve previous on same endpoint", func(t *testing.T) {
		got, err := validateSourceHeaders(ModelSource{BaseURL: prev.BaseURL}, prev)
		if err != nil || got["X-Team"] != "alpha" || got["X-Region"] != "us" {
			t.Fatalf("got %v, err=%v", got, err)
		}
	})

	t.Run("nil headers rejected on endpoint change when previous had headers", func(t *testing.T) {
		if _, err := validateSourceHeaders(ModelSource{BaseURL: "https://other.test/v1"}, prev); err == nil || err.Error() != "MODEL_HEADERS_REQUIRED_FOR_ENDPOINT" {
			t.Fatalf("err = %v, want MODEL_HEADERS_REQUIRED_FOR_ENDPOINT", err)
		}
	})

	t.Run("nil headers allowed on endpoint change when previous had none", func(t *testing.T) {
		got, err := validateSourceHeaders(ModelSource{BaseURL: "https://other.test/v1"}, ModelSource{BaseURL: prev.BaseURL})
		if err != nil || len(got) != 0 {
			t.Fatalf("got %v, err=%v", got, err)
		}
	})

	t.Run("explicit empty map clears headers even across endpoint change", func(t *testing.T) {
		got, err := validateSourceHeaders(ModelSource{BaseURL: "https://other.test/v1", Headers: map[string]string{}}, prev)
		if err != nil || len(got) != 0 {
			t.Fatalf("got %v, err=%v", got, err)
		}
	})

	t.Run("canonicalizes names and inherits empty values on same endpoint", func(t *testing.T) {
		got, err := validateSourceHeaders(ModelSource{
			BaseURL: prev.BaseURL,
			Headers: map[string]string{"x-team": "", "x-custom-id": "val-1"},
		}, prev)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if got["X-Team"] != "alpha" || got["X-Custom-Id"] != "val-1" || len(got) != 2 {
			t.Fatalf("got = %v", got)
		}
	})

	t.Run("empty value rejected on endpoint change when previously set", func(t *testing.T) {
		_, err := validateSourceHeaders(ModelSource{
			BaseURL: "https://other.test/v1",
			Headers: map[string]string{"X-Team": ""},
		}, prev)
		if err == nil || err.Error() != "MODEL_HEADERS_REQUIRED_FOR_ENDPOINT" {
			t.Fatalf("err = %v, want MODEL_HEADERS_REQUIRED_FOR_ENDPOINT", err)
		}
	})

	t.Run("allows exact max header count", func(t *testing.T) {
		headers := make(map[string]string, maxSourceHeaders)
		for i := range maxSourceHeaders {
			headers[fmt.Sprintf("X-H-%d", i)] = "ok"
		}
		got, err := validateSourceHeaders(ModelSource{BaseURL: prev.BaseURL, Headers: headers}, ModelSource{})
		if err != nil || len(got) != maxSourceHeaders {
			t.Fatalf("got len=%d err=%v", len(got), err)
		}
	})

	t.Run("rejects over max header count", func(t *testing.T) {
		headers := make(map[string]string, maxSourceHeaders+1)
		for i := range maxSourceHeaders + 1 {
			headers[fmt.Sprintf("X-H-%d", i)] = "ok"
		}
		if _, err := validateSourceHeaders(ModelSource{BaseURL: prev.BaseURL, Headers: headers}, ModelSource{}); err == nil || err.Error() != "INVALID_MODEL_SOURCE_HEADERS" {
			t.Fatalf("err = %v, want INVALID_MODEL_SOURCE_HEADERS", err)
		}
	})

	t.Run("rejects oversized total header bytes", func(t *testing.T) {
		headers := map[string]string{}
		for i := range 5 {
			headers[fmt.Sprintf("X-Big-%d", i)] = strings.Repeat("v", 3500)
		}
		if _, err := validateSourceHeaders(ModelSource{BaseURL: prev.BaseURL, Headers: headers}, ModelSource{}); err == nil || err.Error() != "INVALID_MODEL_SOURCE_HEADERS" {
			t.Fatalf("err = %v, want INVALID_MODEL_SOURCE_HEADERS", err)
		}
	})

	invalidHeaders := []struct {
		name    string
		headers map[string]string
	}{
		{name: "name too long", headers: map[string]string{strings.Repeat("a", 129): "v"}},
		{name: "invalid field name", headers: map[string]string{"Bad Name": "v"}},
		{name: "case-insensitive duplicate", headers: map[string]string{"x-dup": "1", "X-Dup": "2"}},
		{name: "empty value without previous", headers: map[string]string{"X-New": ""}},
		{name: "whitespace value", headers: map[string]string{"X-Blank": "   "}},
		{name: "value too long", headers: map[string]string{"X-Long": strings.Repeat("v", 4097)}},
		{name: "invalid value with newline", headers: map[string]string{"X-Ctl": "bad\nval"}},
	}
	for _, tc := range invalidHeaders {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateSourceHeaders(ModelSource{BaseURL: prev.BaseURL, Headers: tc.headers}, ModelSource{}); err == nil || err.Error() != "INVALID_MODEL_SOURCE_HEADERS" {
				t.Fatalf("err = %v, want INVALID_MODEL_SOURCE_HEADERS", err)
			}
		})
	}

	reserved := []string{
		"Authorization", "X-Api-Key", "Api-Key", "Proxy-Authorization",
		"Host", "Content-Length", "Content-Type", "Content-Encoding", "Accept-Encoding",
		"Connection", "Proxy-Connection", "Keep-Alive", "Transfer-Encoding", "Upgrade", "Te", "Trailer",
		"Forwarded", "X-Real-Ip", "X-Roami-Internal", "X-Forwarded-For",
	}
	for _, name := range reserved {
		t.Run("reserved_"+name, func(t *testing.T) {
			if _, err := validateSourceHeaders(ModelSource{BaseURL: prev.BaseURL, Headers: map[string]string{name: "v"}}, ModelSource{}); err == nil || err.Error() != "INVALID_MODEL_SOURCE_HEADERS" {
				t.Fatalf("reserved header %q err = %v, want INVALID_MODEL_SOURCE_HEADERS", name, err)
			}
		})
	}
}
