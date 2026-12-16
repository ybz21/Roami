package agent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/agent/daemon"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/fsguard"
)

func runAgentCapability(args []string) int {
	if len(args) > 0 && args[0] == "market" {
		return runAgentMarket(args[1:])
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_ = clihelp.GroupPage("agent capability").Render(os.Stdout)
		return 0
	}
	sub := args[0]
	if sub != "list" && sub != "show" && sub != "call" && sub != "read" {
		fmt.Fprintln(os.Stderr, "unknown capability command")
		return 2
	}
	name := ""
	rest := args[1:]
	if sub != "list" {
		if len(rest) == 0 {
			fmt.Fprintln(os.Stderr, "capability name required")
			return 2
		}
		if rest[0] != "--help" && rest[0] != "-h" {
			name = rest[0]
			rest = rest[1:]
		}
	}
	flags := clihelp.NewCommandFlags("agent capability " + sub)
	query := flags.String("query", "", "capability name or intent")
	kind := flags.String("kind", "all", "all, mcp, skill, cli or tool")
	limit := flags.Int("limit", 10, "page size, 1 to 20")
	offset := flags.Int("offset", 0, "catalog offset")
	input := flags.String("input", "{}", "JSON arguments")
	turn := flags.String("turn", os.Getenv("ROAMI_AGENT_TURN_ID"), "running turn ID")
	call := flags.String("call", os.Getenv("ROAMI_AGENT_TOOL_CALL_ID"), "running tool call ID")
	contextFile := flags.String("context", "", "private professional task context file")
	reference := flags.String("reference", "", "Skill reference path")
	_ = flags.Bool("json", true, "JSON output")
	if err := flags.Parse(rest); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		return 2
	}
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	method, path := "GET", "/v1/tool-directory"
	var body any
	switch sub {
	case "list":
		if *kind != "all" && *kind != "mcp" && *kind != "skill" && *kind != "cli" && *kind != "tool" || *limit < 1 || *limit > 20 || *offset < 0 {
			fmt.Fprintln(os.Stderr, "invalid kind or pagination")
			return 2
		}
		values := url.Values{}
		values.Set("query", *query)
		values.Set("kind", *kind)
		values.Set("limit", strconv.Itoa(*limit))
		values.Set("offset", strconv.Itoa(*offset))
		path += "?" + values.Encode()
	case "show":
		path += "/" + url.PathEscape(name)
	case "call", "read":
		if (sub == "read" && *contextFile == "") || (*contextFile == "" && (*turn == "" || *call == "")) || len(*input) > 100000 {
			fmt.Fprintln(os.Stderr, "running --turn and --call context required")
			return 2
		}
		var arguments map[string]any
		if err := json.Unmarshal([]byte(*input), &arguments); err != nil || arguments == nil {
			fmt.Fprintln(os.Stderr, "input must be a JSON object")
			return 2
		}
		if sub == "read" {
			arguments = map[string]any{"name": name}
			if *reference != "" {
				arguments["reference"] = *reference
			}
			name = "skill_read"
		}
		method, path, body = "POST", path+"/"+url.PathEscape(name)+"/call", map[string]any{"turnId": *turn, "toolCallId": *call, "arguments": arguments}
		if *contextFile != "" {
			explicitCall := false
			flags.Visit(func(flag *flag.Flag) {
				if flag.Name == "call" {
					explicitCall = true
				}
			})
			if !explicitCall {
				*call = ""
			}
			resolvedContext, err := resolveCapabilityContextPath(paths, *contextFile)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			context, err := readCapabilityContext(resolvedContext)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
			if *call == "" {
				var id [16]byte
				if _, err := rand.Read(id[:]); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 1
				}
				*call = hex.EncodeToString(id[:])
			}
			body = map[string]any{"executionContext": context, "requestId": *call, "arguments": arguments}
		}
	}
	raw, err := daemon.Request(paths.Socket, method, path, body)
	if len(raw) > 0 {
		fmt.Println(string(raw))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if *contextFile != "" {
			fmt.Fprintf(os.Stderr, "request ID: %s; recover only with this ID and the same arguments\n", *call)
		}
		return 1
	}
	if *contextFile != "" && method == "POST" {
		var receipt struct {
			Data struct {
				State string `json:"state"`
			} `json:"data"`
		}
		if json.Unmarshal(raw, &receipt) != nil || receipt.Data.State != "succeeded" {
			fmt.Fprintf(os.Stderr, "capability outcome: %s (request ID: %s)\n", receipt.Data.State, *call)
			return 1
		}
	}
	return 0
}

func resolveCapabilityContextPath(paths agentruntime.Paths, raw string) (string, error) {
	if raw == "" || strings.ContainsAny(raw, `/\`) || strings.HasSuffix(raw, ".json") {
		return raw, nil
	}
	if len(raw) < 12 || len(raw) > 64 {
		return "", fmt.Errorf("CAPABILITY_CONTEXT_UNAVAILABLE")
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", fmt.Errorf("CAPABILITY_CONTEXT_UNAVAILABLE")
		}
	}
	return filepath.Join(paths.Storage.Data, "agents", "capability-contexts", raw+".json"), nil
}

func readCapabilityContext(path string) (map[string]any, error) {
	f, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return nil, fmt.Errorf("CAPABILITY_CONTEXT_UNAVAILABLE")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return nil, fmt.Errorf("CAPABILITY_CONTEXT_PRIVATE_FILE_REQUIRED")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	var context map[string]any
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &context) != nil || context == nil {
		return nil, fmt.Errorf("INVALID_CAPABILITY_CONTEXT")
	}
	return context, nil
}
