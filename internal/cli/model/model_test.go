package model

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestModelAllowanceAndUsage(t *testing.T) {
	var paths []string
	req := func(method, path string, body []byte) ([]byte, error) {
		paths = append(paths, method+" "+path)
		if strings.HasPrefix(path, "/v1/model-gateway/allowance") {
			return []byte(`{"data":{"currency":"USD","spent":1.2,"limit":10}}`), nil
		}
		return []byte(`{"data":{"days":3,"totalCalls":12}}`), nil
	}
	var out, errOut bytes.Buffer
	if code := RunWith(req, []string{"allowance", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("allowance code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"spent":1.2`) {
		t.Fatalf("unexpected allowance output: %s", out.String())
	}
	out.Reset()
	if code := RunWith(req, []string{"usage", "--days", "3", "--agent", "codex", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("usage code=%d err=%s", code, errOut.String())
	}
	if len(paths) != 2 || paths[0] != "GET /v1/model-gateway/allowance" || !strings.Contains(paths[1], "days=3") || !strings.Contains(paths[1], "agentKind=codex") {
		t.Fatalf("unexpected paths: %+v", paths)
	}
}

func TestModelSourcesAndDiscover(t *testing.T) {
	var gotDiscover map[string]string
	req := func(method, path string, body []byte) ([]byte, error) {
		switch method + " " + path {
		case "GET /v1/model-gateway/catalog":
			return []byte(`{"data":{"revision":"rev-9","sources":[{"id":"openrouter","name":"OpenRouter","protocol":"openai-completions","authMode":"bearer","hasKey":true,"baseUrl":"https://openrouter.ai/api/v1"}]}}`), nil
		case "POST /v1/model-gateway/catalog/source-models":
			_ = json.Unmarshal(body, &gotDiscover)
			return []byte(`{"data":{"models":[{"id":"openai/gpt-5"},{"id":"anthropic/claude-4"}]}}`), nil
		default:
			t.Fatalf("unexpected request: %s %s", method, path)
			return nil, nil
		}
	}
	var out, errOut bytes.Buffer
	if code := RunWith(req, []string{"sources", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("sources code=%d err=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"openrouter"`) || !strings.Contains(out.String(), `"rev-9"`) {
		t.Fatalf("unexpected sources output: %s", out.String())
	}
	out.Reset()
	if code := RunWith(req, []string{"discover", "--source", "openrouter"}, &out, &errOut); code != 0 {
		t.Fatalf("discover code=%d err=%s", code, errOut.String())
	}
	if gotDiscover["sourceId"] != "openrouter" || gotDiscover["revision"] != "rev-9" {
		t.Fatalf("unexpected discover body: %+v", gotDiscover)
	}
	if !strings.Contains(out.String(), "openai/gpt-5") {
		t.Fatalf("unexpected discover output: %s", out.String())
	}
}
