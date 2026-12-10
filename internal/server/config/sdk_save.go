package config

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strings"
)

// SaveSDK persists the sdk: section to config.yaml while preserving comments and other sections.
func SaveSDK(path string, s SDK) error {
	if path == "" {
		path = ResolvePath()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		b = nil
	}

	block := renderSDKSection(s)

	var out bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	inSDK := false
	replaced := false

	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)

		if !inSDK {
			if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") &&
				(trimmed == "sdk:" || strings.HasPrefix(trimmed, "sdk:")) {
				inSDK = true
				replaced = true
				out.WriteString(block)
				continue
			}
			out.WriteString(line + "\n")
			continue
		}

		// End of sdk: section when hitting the next top-level key.
		if trimmed != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(trimmed, "#") {
			inSDK = false
			out.WriteString("\n" + line + "\n")
			continue
		}
	}

	if !replaced {
		if out.Len() > 0 && !bytes.HasSuffix(out.Bytes(), []byte("\n\n")) {
			if !bytes.HasSuffix(out.Bytes(), []byte("\n")) {
				out.WriteByte('\n')
			}
			out.WriteByte('\n')
		}
		out.WriteString("# ── 第三方 Agent UI SDK 接入（由设置页写入）──\n")
		out.WriteString(block)
	}

	return os.WriteFile(path, out.Bytes(), 0o600)
}

func renderSDKSection(s SDK) string {
	var b strings.Builder
	b.WriteString("sdk:\n")
	if s.Enabled {
		b.WriteString("  enabled: true\n")
	} else {
		b.WriteString("  enabled: false\n")
	}
	if strings.TrimSpace(s.APIKey) != "" {
		fmt.Fprintf(&b, "  api_key: %s\n", yamlQuote(strings.TrimSpace(s.APIKey)))
	}
	writeYAMLStringList(&b, "allowed_origins", s.AllowedOrigins)
	writeYAMLStringList(&b, "frame_ancestors", s.FrameAncestors)
	writeYAMLStringList(&b, "allowed_roots", s.AllowedRoots)
	writeYAMLStringList(&b, "allowed_mcp_hosts", s.AllowedMCPHosts)
	if s.MaxUploadBytes > 0 && s.MaxUploadBytes != 100<<20 {
		fmt.Fprintf(&b, "  max_upload_bytes: %d\n", s.MaxUploadBytes)
	}
	return b.String()
}

func writeYAMLStringList(b *strings.Builder, key string, items []string) {
	cleaned := CleanStringList(items)
	if len(cleaned) == 0 {
		return
	}
	fmt.Fprintf(b, "  %s:\n", key)
	for _, item := range cleaned {
		fmt.Fprintf(b, "    - %s\n", yamlQuote(item))
	}
}

// CleanStringList trims whitespace, drops empty entries, and deduplicates preserving order.
func CleanStringList(items []string) []string {
	out := make([]string, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, raw := range items {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
