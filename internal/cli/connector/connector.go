// Package connector implements `roami connector ls|accounts|sync|query|digest|act`,
// a thin cross-source aggregator that fans out to all enabled category="connector"
// plugins using the canonical pkg/plugin/sdk contract.
package connector

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/plugin"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/pkg/plugin/manifest"
	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

// Runner abstracts plugin discovery and command invocation for deterministic tests.
type Runner interface {
	ListPlugins() ([]plugin.RegisteredPlugin, error)
	Invoke(p plugin.RegisteredPlugin, handler string, params map[string]string) (json.RawMessage, error)
}

type hostRunner struct {
	rt runtime.Runtime
}

func (r hostRunner) open() (plugin.Env, *plugin.Store, error) {
	env := plugin.NewEnv(r.rt)
	store, err := plugin.Open(env)
	if err != nil {
		return env, nil, err
	}
	if err := plugin.SyncBuiltins(store); err != nil {
		store.Close()
		return env, nil, err
	}
	return env, store, nil
}

func (r hostRunner) ListPlugins() ([]plugin.RegisteredPlugin, error) {
	_, store, err := r.open()
	if err != nil {
		return nil, err
	}
	defer store.Close()
	return store.List()
}

func (r hostRunner) Invoke(p plugin.RegisteredPlugin, handler string, params map[string]string) (json.RawMessage, error) {
	env, store, err := r.open()
	if err != nil {
		return nil, err
	}
	defer store.Close()
	wd, _ := os.Getwd()
	hosted, err := plugin.StartPlugin(env, store, p, cliActor(), wd, 0, false)
	if err != nil {
		return nil, err
	}
	defer hosted.Close()
	return hosted.Invoke(handler, params, 2*time.Minute)
}

func cliActor() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return "cli:" + u.Username
	}
	return "cli:user"
}

// Run dispatches `roami connector <subcommand>`.
func Run(args []string) int {
	return RunWith(hostRunner{rt: runtime.New()}, args, os.Stdout, os.Stderr)
}

// RunWith executes `roami connector` against an injected Runner and writers.
func RunWith(runner Runner, args []string, out, errOut io.Writer) int {
	if len(args) == 0 || clihelp.IsHelp(args[0]) {
		_ = clihelp.GroupPage("connector").Render(out)
		return 0
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "ls", "list":
		return runList(runner, rest, out, errOut)
	case sdk.ConnectorCmdAccounts:
		return runAccounts(runner, rest, out, errOut)
	case sdk.ConnectorCmdSync:
		return runSync(runner, rest, out, errOut)
	case sdk.ConnectorCmdQuery:
		return runQuery(runner, rest, out, errOut)
	case sdk.ConnectorCmdDigest:
		return runDigest(runner, rest, out, errOut)
	case sdk.ConnectorCmdAct:
		return runAct(runner, rest, out, errOut)
	default:
		fmt.Fprintf(errOut, "unknown connector command %q; use roami connector --help\n", sub)
		return 2
	}
}

func filterConnectors(plugins []plugin.RegisteredPlugin, onlyEnabled bool, filter string) []plugin.RegisteredPlugin {
	filter = strings.TrimSpace(filter)
	out := make([]plugin.RegisteredPlugin, 0)
	for _, p := range plugins {
		if p.Manifest.Category != "connector" {
			continue
		}
		if onlyEnabled && !p.Enabled {
			continue
		}
		if filter != "" && p.Manifest.ID != filter && p.Manifest.Name != filter {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Manifest.ID < out[j].Manifest.ID })
	return out
}

func hasHandler(p plugin.RegisteredPlugin, handler string) bool {
	suffix := "." + handler
	for _, c := range p.Manifest.Contributes.Commands {
		if c.ID == handler || strings.HasSuffix(c.ID, suffix) {
			return true
		}
	}
	return false
}

type fanoutResult struct {
	plugin plugin.RegisteredPlugin
	raw    json.RawMessage
	err    error
}

func fanout(runner Runner, plugins []plugin.RegisteredPlugin, handler string, params map[string]string) []fanoutResult {
	results := make([]fanoutResult, len(plugins))
	var wg sync.WaitGroup
	for i, p := range plugins {
		if !hasHandler(p, handler) {
			continue
		}
		wg.Add(1)
		go func(idx int, target plugin.RegisteredPlugin) {
			defer wg.Done()
			cloned := make(map[string]string, len(params))
			for k, v := range params {
				cloned[k] = v
			}
			raw, err := runner.Invoke(target, handler, cloned)
			results[idx] = fanoutResult{plugin: target, raw: raw, err: err}
		}(i, p)
	}
	wg.Wait()
	out := make([]fanoutResult, 0, len(plugins))
	for _, r := range results {
		if r.plugin.Manifest.ID != "" {
			out = append(out, r)
		}
	}
	return out
}

func writeJSON(out io.Writer, v any) int {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return 1
	}
	return 0
}

type connectorListEntry struct {
	PluginID    string                           `json:"pluginId"`
	Name        string                           `json:"name"`
	DisplayName string                           `json:"displayName,omitempty"`
	Version     string                           `json:"version"`
	Enabled     bool                             `json:"enabled"`
	Commands    []string                         `json:"commands"`
	Platforms   []manifest.ConnectorCatalogEntry `json:"platforms,omitempty"`
}

func runList(runner Runner, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("connector ls")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	onlyEnabled := fs.Bool("enabled", false, "only enabled connector plugins")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	plugins, err := runner.ListPlugins()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	connectors := filterConnectors(plugins, *onlyEnabled, "")
	rows := make([]connectorListEntry, 0, len(connectors))
	standardCmds := []string{sdk.ConnectorCmdAccounts, sdk.ConnectorCmdSync, sdk.ConnectorCmdQuery, sdk.ConnectorCmdDigest, sdk.ConnectorCmdAct}
	for _, p := range connectors {
		cmds := make([]string, 0, len(standardCmds))
		for _, c := range standardCmds {
			if hasHandler(p, c) {
				cmds = append(cmds, c)
			}
		}
		rows = append(rows, connectorListEntry{
			PluginID:    p.Manifest.ID,
			Name:        p.Manifest.Name,
			DisplayName: p.Manifest.DisplayName.Get("zh-CN"),
			Version:     p.Manifest.Version,
			Enabled:     p.Enabled,
			Commands:    cmds,
			Platforms:   p.Manifest.Contributes.Connectors,
		})
	}
	if *asJSON {
		return writeJSON(out, map[string]any{"connectors": rows, "count": len(rows)})
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "未发现已注册的连接器插件。")
		return 0
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PLUGIN\tSTATE\tPLATFORMS\tCOMMANDS")
	for _, r := range rows {
		state := "disabled"
		if r.Enabled {
			state = "enabled"
		}
		plats := make([]string, 0, len(r.Platforms))
		for _, pl := range r.Platforms {
			if pl.ID != "" {
				plats = append(plats, pl.ID)
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.PluginID, state, strings.Join(plats, ","), strings.Join(r.Commands, ","))
	}
	_ = tw.Flush()
	return 0
}

func runAccounts(runner Runner, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("connector accounts")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	pluginFilter := fs.String("plugin", "", "limit to one connector plugin ID or name")
	platform := fs.String("platform", "", "filter by platform")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	plugins, err := runner.ListPlugins()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	targets := filterConnectors(plugins, true, *pluginFilter)
	params := map[string]string{}
	if *platform != "" {
		params["platform"] = *platform
	}
	results := fanout(runner, targets, sdk.ConnectorCmdAccounts, params)
	accounts := make([]map[string]any, 0)
	partialErrors := make([]string, 0)
	for _, r := range results {
		if r.err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: %v", r.plugin.Manifest.ID, r.err))
			continue
		}
		var payload struct {
			Accounts []map[string]any `json:"accounts"`
		}
		if err := json.Unmarshal(r.raw, &payload); err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: invalid accounts response: %v", r.plugin.Manifest.ID, err))
			continue
		}
		for _, acc := range payload.Accounts {
			if _, ok := acc["pluginId"]; !ok {
				acc["pluginId"] = r.plugin.Manifest.ID
			}
			accounts = append(accounts, acc)
		}
	}
	if *asJSON {
		return writeJSON(out, map[string]any{"accounts": accounts, "count": len(accounts), "partialErrors": partialErrors})
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "PLUGIN\tPLATFORM\tACCOUNT\tSTATUS")
	for _, acc := range accounts {
		fmt.Fprintf(tw, "%v\t%v\t%v\t%v\n", acc["pluginId"], acc["platform"], firstNonEmpty(acc["name"], acc["accountName"], acc["id"]), firstNonEmpty(acc["status"], acc["state"], "ok"))
	}
	_ = tw.Flush()
	for _, pe := range partialErrors {
		fmt.Fprintln(errOut, "partial error:", pe)
	}
	return 0
}

func runSync(runner Runner, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("connector sync")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	pluginFilter := fs.String("plugin", "", "limit to one connector plugin ID or name")
	platform := fs.String("platform", "", "filter by platform")
	account := fs.String("account", "", "filter by account ID")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	plugins, err := runner.ListPlugins()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	targets := filterConnectors(plugins, true, *pluginFilter)
	params := map[string]string{}
	if *platform != "" {
		params["platform"] = *platform
	}
	if *account != "" {
		params["account"] = *account
	}
	results := fanout(runner, targets, sdk.ConnectorCmdSync, params)
	syncedTotal, newItemsTotal := 0, 0
	perPlugin := make([]map[string]any, 0, len(results))
	partialErrors := make([]string, 0)
	for _, r := range results {
		if r.err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: %v", r.plugin.Manifest.ID, r.err))
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(r.raw, &payload); err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: invalid sync response: %v", r.plugin.Manifest.ID, err))
			continue
		}
		payload["pluginId"] = r.plugin.Manifest.ID
		syncedTotal += intField(payload["synced"])
		newItemsTotal += intField(payload["newItems"])
		if errs := stringSliceField(payload["partialErrors"]); len(errs) > 0 {
			for _, e := range errs {
				partialErrors = append(partialErrors, fmt.Sprintf("%s: %s", r.plugin.Manifest.ID, e))
			}
		}
		perPlugin = append(perPlugin, payload)
	}
	if *asJSON {
		return writeJSON(out, map[string]any{
			"synced":        syncedTotal,
			"newItems":      newItemsTotal,
			"results":       perPlugin,
			"partialErrors": partialErrors,
		})
	}
	fmt.Fprintf(out, "已同步 %d 个连接器插件（synced=%d, newItems=%d）\n", len(perPlugin), syncedTotal, newItemsTotal)
	for _, pe := range partialErrors {
		fmt.Fprintln(errOut, "partial error:", pe)
	}
	return 0
}

func runQuery(runner Runner, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("connector query")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	pluginFilter := fs.String("plugin", "", "limit to one connector plugin ID or name")
	q := fs.String("q", "", "keyword search")
	since := fs.String("since", "", "start timestamp (RFC3339 or unix ms)")
	hours := fs.Int("hours", 0, "lookback window in hours")
	unread := fs.Bool("unread", false, "only unread items")
	platform := fs.String("platform", "", "filter by platform")
	account := fs.String("account", "", "filter by account ID")
	threadID := fs.String("thread", "", "filter by thread ID")
	limit := fs.Int("limit", 50, "maximum items to return")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *limit <= 0 {
		*limit = 50
	}
	plugins, err := runner.ListPlugins()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	targets := filterConnectors(plugins, true, *pluginFilter)
	params := map[string]string{"limit": strconv.Itoa(*limit)}
	if *q != "" {
		params["q"] = *q
	}
	if *since != "" {
		params["since"] = *since
	}
	if *hours > 0 {
		params["hours"] = strconv.Itoa(*hours)
	}
	if *unread {
		params["unread_only"] = "true"
	}
	if *platform != "" {
		params["platform"] = *platform
	}
	if *account != "" {
		params["account"] = *account
	}
	if *threadID != "" {
		params["thread_id"] = *threadID
	}
	results := fanout(runner, targets, sdk.ConnectorCmdQuery, params)
	items := make([]sdk.ConnectorItem, 0)
	sources := make([]string, 0, len(results))
	partialErrors := make([]string, 0)
	for _, r := range results {
		if r.err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: %v", r.plugin.Manifest.ID, r.err))
			continue
		}
		sources = append(sources, r.plugin.Manifest.ID)
		var payload sdk.ConnectorQueryResponse
		if err := json.Unmarshal(r.raw, &payload); err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: invalid query response: %v", r.plugin.Manifest.ID, err))
			continue
		}
		for _, item := range payload.Items {
			if item.Source.PluginID == "" {
				item.Source.PluginID = r.plugin.Manifest.ID
			}
			items = append(items, item)
		}
		for _, pe := range payload.PartialErrors {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: %s", r.plugin.Manifest.ID, pe))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAtMs != items[j].CreatedAtMs {
			return items[i].CreatedAtMs > items[j].CreatedAtMs
		}
		return items[i].ItemUID < items[j].ItemUID
	})
	if len(items) > *limit {
		items = items[:*limit]
	}
	if *asJSON {
		return writeJSON(out, map[string]any{
			"items":         items,
			"count":         len(items),
			"sources":       sources,
			"partialErrors": partialErrors,
		})
	}
	tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "TIME\tPLATFORM\tAUTHOR\tTITLE/BODY")
	for _, it := range items {
		ts := ""
		if it.CreatedAtMs > 0 {
			ts = time.UnixMilli(it.CreatedAtMs).Format("01-02 15:04")
		}
		snippet := strings.ReplaceAll(strings.TrimSpace(it.BodyText), "\n", " ")
		if it.Title != "" {
			snippet = it.Title + " — " + snippet
		}
		if len([]rune(snippet)) > 80 {
			snippet = string([]rune(snippet)[:80]) + "…"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", ts, it.Source.Platform, firstNonEmpty(it.Author.Name, it.Author.ID, "-"), snippet)
	}
	_ = tw.Flush()
	for _, pe := range partialErrors {
		fmt.Fprintln(errOut, "partial error:", pe)
	}
	return 0
}

func runDigest(runner Runner, args []string, out, errOut io.Writer) int {
	fs := clihelp.NewCommandFlags("connector digest")
	fs.SetOutput(errOut)
	asJSON := fs.Bool("json", false, "JSON output")
	pluginFilter := fs.String("plugin", "", "limit to one connector plugin ID or name")
	hours := fs.Int("hours", 24, "lookback window in hours")
	platform := fs.String("platform", "", "filter by platform")
	unread := fs.Bool("unread", false, "only unread items")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if *hours <= 0 {
		*hours = 24
	}
	plugins, err := runner.ListPlugins()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	targets := filterConnectors(plugins, true, *pluginFilter)
	params := map[string]string{"hours": strconv.Itoa(*hours)}
	if *platform != "" {
		params["platform"] = *platform
	}
	if *unread {
		params["unread_only"] = "true"
	}
	results := fanout(runner, targets, sdk.ConnectorCmdDigest, params)
	digests := make([]map[string]any, 0, len(results))
	partialErrors := make([]string, 0)
	for _, r := range results {
		if r.err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: %v", r.plugin.Manifest.ID, r.err))
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(r.raw, &payload); err != nil {
			partialErrors = append(partialErrors, fmt.Sprintf("%s: invalid digest response: %v", r.plugin.Manifest.ID, err))
			continue
		}
		payload["pluginId"] = r.plugin.Manifest.ID
		digests = append(digests, payload)
	}
	if *asJSON {
		return writeJSON(out, map[string]any{
			"hours":         *hours,
			"digests":       digests,
			"count":         len(digests),
			"partialErrors": partialErrors,
		})
	}
	for _, d := range digests {
		fmt.Fprintf(out, "=== %v ===\n", d["pluginId"])
		if s, ok := d["summary"].(string); ok && s != "" {
			fmt.Fprintln(out, s)
		} else {
			_ = writeJSON(out, d)
		}
	}
	for _, pe := range partialErrors {
		fmt.Fprintln(errOut, "partial error:", pe)
	}
	return 0
}

func runAct(runner Runner, args []string, out, errOut io.Writer) int {
	if len(args) > 0 && clihelp.IsHelp(args[0]) {
		fs := clihelp.NewCommandFlags("connector act")
		fs.SetOutput(out)
		fs.Usage()
		return 0
	}
	pluginFilter := ""
	params := map[string]string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--plugin" && i+1 < len(args) {
			pluginFilter = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(arg, "--plugin=") {
			pluginFilter = strings.TrimPrefix(arg, "--plugin=")
			continue
		}
		if !strings.HasPrefix(arg, "--") && pluginFilter == "" {
			pluginFilter = arg
			continue
		}
		if strings.HasPrefix(arg, "--") {
			key := strings.TrimPrefix(arg, "--")
			if k, v, ok := strings.Cut(key, "="); ok {
				params[k] = v
			} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				params[key] = args[i+1]
				i++
			} else {
				params[key] = "true"
			}
		}
	}
	if pluginFilter == "" {
		fmt.Fprintln(errOut, "usage: roami connector act --plugin <id|name> [--key value ...]")
		return 2
	}
	plugins, err := runner.ListPlugins()
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	targets := filterConnectors(plugins, true, pluginFilter)
	if len(targets) == 0 {
		fmt.Fprintf(errOut, "enabled connector plugin %q not found\n", pluginFilter)
		return 1
	}
	if !hasHandler(targets[0], sdk.ConnectorCmdAct) {
		fmt.Fprintf(errOut, "connector plugin %q does not implement act\n", targets[0].Manifest.ID)
		return 1
	}
	raw, err := runner.Invoke(targets[0], sdk.ConnectorCmdAct, params)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	if len(raw) > 0 {
		fmt.Fprintln(out, string(raw))
	}
	return 0
}

func firstNonEmpty(vals ...any) string {
	for _, v := range vals {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

func intField(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}

func stringSliceField(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}
