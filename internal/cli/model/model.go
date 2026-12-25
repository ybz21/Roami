package model

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/agent/daemon"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/modelgateway"
)

// Requester abstracts local model-gateway Unix socket requests for testing.
type Requester func(method, path string, body []byte) ([]byte, error)

func defaultRequester() (Requester, error) {
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		return nil, err
	}
	sock := modelgateway.Socket(paths.Socket)
	return func(method, path string, body []byte) ([]byte, error) {
		return daemon.Request(sock, method, path, body)
	}, nil
}

func Run(args []string) int {
	req, err := defaultRequester()
	if err != nil {
		if len(args) == 0 || clihelp.IsHelp(args[0]) {
			_ = clihelp.GroupPage("model").Render(os.Stdout)
			return 0
		}
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return RunWith(req, args, os.Stdout, os.Stderr)
}

func RunWith(req Requester, args []string, out, errOut io.Writer) int {
	if len(args) == 0 || clihelp.IsHelp(args[0]) {
		_ = clihelp.GroupPage("model").Render(out)
		return 0
	}
	switch args[0] {
	case "list", "ls":
		return runList(req, args[1:], out, errOut)
	case "allowance":
		return runAllowance(req, args[1:], out, errOut)
	case "usage":
		return runUsage(req, args[1:], out, errOut)
	case "sources":
		return runSources(req, args[1:], out, errOut)
	case "discover":
		return runDiscover(req, args[1:], out, errOut)
	default:
		fmt.Fprintln(errOut, "unknown model command; use roami model --help")
		return 2
	}
}

func runList(req Requester, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("model list")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	all := fs.Bool("all", false, "include cached upstream models that are not configured")
	refresh := fs.Bool("refresh", false, "refresh upstream capability metadata")
	free := fs.Bool("free", false, "only confirmed free models or saved free-only pools")
	enabled := fs.Bool("enabled", false, "only enabled gateway routes")
	route := fs.String("route", "", "look up a route by saved ID, alias, or gateway model ID")
	capability := fs.String("capability", "", "filter by advertised capability")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(errOut, "unexpected positional arguments")
		return 2
	}
	valid := false
	for _, name := range []string{"", "text", "image", "audio", "video", "tools", "reasoning", "structuredOutput", "streaming"} {
		valid = valid || *capability == name
	}
	if !valid {
		fmt.Fprintln(errOut, "unknown model capability")
		return 2
	}
	query := url.Values{"all": {fmt.Sprint(*all)}, "refresh": {fmt.Sprint(*refresh)}, "free": {fmt.Sprint(*free)}, "enabled": {fmt.Sprint(*enabled)}, "route": {*route}, "capability": {*capability}}
	raw, err := req("GET", "/v1/model-gateway/models?"+query.Encode(), nil)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if *asJSON {
		fmt.Fprintln(out, string(raw))
		return 0
	}
	var reply struct {
		Data struct {
			Models   []modelgateway.ModelDirectoryRow `json:"models"`
			Failures []string                         `json:"refreshFailures"`
		} `json:"data"`
	}
	if err = json.Unmarshal(raw, &reply); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTYPE\tSTATE\tPRICE\tIMAGE\tTOOLS\tREASONING\tSTRUCTURED\tCONTEXT\tGATEWAY MODEL")
	for _, row := range reply.Data.Models {
		state := "upstream"
		if row.Configured {
			state = "enabled"
			if !row.Enabled {
				state = "disabled"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", row.ID, row.Kind, state, row.Pricing, row.Capabilities["image"].Support, row.Capabilities["tools"].Support, row.Capabilities["reasoning"].Support, row.Capabilities["structuredOutput"].Support, modelContextLabel(row.ContextWindow), row.GatewayModelID)
	}
	_ = tw.Flush()
	if len(reply.Data.Failures) > 0 {
		fmt.Fprintln(errOut, "metadata refresh failed for sources:", strings.Join(reply.Data.Failures, ", "))
	}
	return 0
}

func runAllowance(req Requester, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("model allowance")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	raw, err := req("GET", "/v1/model-gateway/allowance", nil)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if *asJSON {
		fmt.Fprintln(out, string(raw))
		return 0
	}
	var reply struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		fmt.Fprintln(out, string(raw))
		return 0
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(reply.Data)
	return 0
}

func runUsage(req Requester, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("model usage")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	days := fs.Int("days", 7, "days window (0-90)")
	day := fs.String("day", "", "specific day YYYY-MM-DD")
	source := fs.String("source", "", "filter by usage source")
	agentKind := fs.String("agent", "", "filter by agent kind")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	q := url.Values{"days": {strconv.Itoa(*days)}}
	if *day != "" {
		q.Set("day", *day)
	}
	if *source != "" {
		q.Set("source", *source)
	}
	if *agentKind != "" {
		q.Set("agentKind", *agentKind)
	}
	raw, err := req("GET", "/v1/model-gateway/usage?"+q.Encode(), nil)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if *asJSON {
		fmt.Fprintln(out, string(raw))
		return 0
	}
	var reply struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		fmt.Fprintln(out, string(raw))
		return 0
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	_ = enc.Encode(reply.Data)
	return 0
}

func runSources(req Requester, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("model sources")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	raw, err := req("GET", "/v1/model-gateway/catalog", nil)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	var reply struct {
		Data struct {
			Revision string `json:"revision"`
			Sources  []struct {
				ID             string `json:"id"`
				Name           string `json:"name"`
				Protocol       string `json:"protocol"`
				AuthMode       string `json:"authMode,omitempty"`
				BaseURL        string `json:"baseUrl"`
				HasKey         bool   `json:"hasKey,omitempty"`
				Connector      string `json:"connector,omitempty"`
				PluginSourceID string `json:"pluginSourceId,omitempty"`
			} `json:"sources"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"revision": reply.Data.Revision,
			"sources":  reply.Data.Sources,
			"count":    len(reply.Data.Sources),
		})
		return 0
	}
	if len(reply.Data.Sources) == 0 {
		fmt.Fprintln(out, "未配置任何模型源。")
		return 0
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tPROTOCOL\tAUTH\tBASE URL")
	for _, s := range reply.Data.Sources {
		auth := "no-key"
		switch {
		case s.Connector != "" || s.PluginSourceID != "":
			auth = "plugin"
		case s.HasKey:
			auth = "key"
		case s.AuthMode != "":
			auth = s.AuthMode
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.ID, s.Name, s.Protocol, auth, s.BaseURL)
	}
	_ = tw.Flush()
	return 0
}

func runDiscover(req Requester, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("model discover")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	sourceID := fs.String("source", "", "refresh one configured source ID (omit to refresh all)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if strings.TrimSpace(*sourceID) == "" {
		raw, err := req("GET", "/v1/model-gateway/models?all=true&refresh=true", nil)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		fmt.Fprintln(out, string(raw))
		return 0
	}
	catRaw, err := req("GET", "/v1/model-gateway/catalog", nil)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	var cat struct {
		Data struct {
			Revision string `json:"revision"`
		} `json:"data"`
	}
	if err := json.Unmarshal(catRaw, &cat); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	body, _ := json.Marshal(map[string]string{
		"sourceId": strings.TrimSpace(*sourceID),
		"revision": cat.Data.Revision,
	})
	raw, err := req("POST", "/v1/model-gateway/catalog/source-models", body)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if *asJSON {
		fmt.Fprintln(out, string(raw))
		return 0
	}
	var reply struct {
		Data struct {
			Models []struct {
				ID string `json:"id"`
			} `json:"models"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil || len(reply.Data.Models) == 0 {
		fmt.Fprintln(out, string(raw))
		return 0
	}
	for _, m := range reply.Data.Models {
		fmt.Fprintln(out, m.ID)
	}
	return 0
}

func modelContextLabel(value int) string {
	if value <= 0 {
		return "unknown"
	}
	return strconv.Itoa(value)
}
