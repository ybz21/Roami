package okrcli

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/okr"
)

func parseCSVList(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

const maxBatchFileBytes = 512 << 10

func readBatchMetricRequests(filePath string, stdin io.Reader, defaultDate string) ([]okr.RecordMetricRequest, error) {
	var reader io.Reader = stdin
	if filePath != "-" {
		f, err := os.Open(filePath)
		if err != nil {
			return nil, fmt.Errorf("读取批量文件 %s 失败: %w", filePath, err)
		}
		defer f.Close()
		reader = f
	}
	raw, err := io.ReadAll(io.LimitReader(reader, maxBatchFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxBatchFileBytes {
		return nil, fmt.Errorf("批量输入超过 512 KiB 限制")
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("批量输入为空")
	}
	type rawItem struct {
		MetricID string   `json:"metricId"`
		Date     string   `json:"date"`
		Value    *float64 `json:"value"`
		Evidence string   `json:"evidence"`
		Note     string   `json:"note"`
	}
	var rawItems []rawItem
	if raw[0] == '[' {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&rawItems); err != nil {
			return nil, fmt.Errorf("解析批量指标数组失败: %w", err)
		}
		if err := dec.Decode(new(any)); err != io.EOF {
			if err != nil {
				return nil, fmt.Errorf("解析批量指标数组失败: 存在多余内容: %w", err)
			}
			return nil, fmt.Errorf("解析批量指标数组失败: 存在多余的 JSON 内容")
		}
	} else if raw[0] == '{' {
		var wrapper struct {
			Items []rawItem `json:"items"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&wrapper); err != nil {
			return nil, fmt.Errorf("解析批量指标对象失败（需要 {\"items\":[...]}）: %w", err)
		}
		if err := dec.Decode(new(any)); err != io.EOF {
			if err != nil {
				return nil, fmt.Errorf("解析批量指标对象失败（需要 {\"items\":[...]}）: 存在多余内容: %w", err)
			}
			return nil, fmt.Errorf("解析批量指标对象失败（需要 {\"items\":[...]}）: 存在多余的 JSON 内容")
		}
		rawItems = wrapper.Items
	} else {
		return nil, fmt.Errorf("批量输入必须是 JSON 数组或 {\"items\":[...]} 对象")
	}
	if len(rawItems) == 0 {
		return nil, fmt.Errorf("批量输入至少需要一条指标记录")
	}
	items := make([]okr.RecordMetricRequest, 0, len(rawItems))
	for i, item := range rawItems {
		metricID := strings.TrimSpace(item.MetricID)
		if metricID == "" {
			return nil, fmt.Errorf("第 %d 条记录缺少 metricId", i+1)
		}
		if item.Value == nil || math.IsNaN(*item.Value) || math.IsInf(*item.Value, 0) {
			return nil, fmt.Errorf("第 %d 条记录 (%s) 缺少有效数值 value", i+1, metricID)
		}
		dateVal := strings.TrimSpace(item.Date)
		if dateVal == "" {
			dateVal = defaultDate
		} else {
			parsed, parseErr := time.Parse(time.DateOnly, dateVal)
			if parseErr != nil || parsed.Format(time.DateOnly) != dateVal {
				return nil, fmt.Errorf("第 %d 条记录 (%s) date 格式必须为 YYYY-MM-DD: %q", i+1, metricID, dateVal)
			}
		}
		evPath, err := cleanRelativeEvidencePath(item.Evidence)
		if err != nil {
			return nil, fmt.Errorf("第 %d 条记录 (%s): %w", i+1, metricID, err)
		}
		items = append(items, okr.RecordMetricRequest{
			MetricID: metricID,
			Date:     dateVal,
			Value:    *item.Value,
			Evidence: evPath,
			Note:     strings.TrimSpace(item.Note),
		})
	}
	if encoded, err := json.Marshal(map[string]any{"items": items}); err == nil && len(encoded) > maxBatchFileBytes {
		return nil, fmt.Errorf("批量请求体超过 512 KiB 限制")
	}
	return items, nil
}

func runMetricList(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr metric list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("metric list", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	view, err := client.GetDashboardSpec(projectID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_REQUEST_FAILED", err)
		return 1
	}
	if err := renderMetricList(out, view, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runMetricUpsert(mode string, args []string, out, stderr io.Writer) int {
	helpTopic := "metric " + mode
	fs := flag.NewFlagSet("okr "+helpTopic, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	id := fs.String("id", "", "")
	name := fs.String("name", "", "")
	unit := fs.String("unit", "", "")
	source := fs.String("source", "", "")
	repo := fs.String("repo", "", "")
	field := fs.String("field", "", "")
	rawTarget := fs.String("target", "", "")
	clearTarget := fs.Bool("clear-target", false, "")
	direction := fs.String("direction", "", "")
	description := fs.String("description", "", "")
	includeDashboard := fs.Bool("dashboard", true, "")
	widgetID := fs.String("widget", "", "")
	chartType := fs.String("chart", "", "")
	group := fs.String("group", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp(helpTopic, out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	provided := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })

	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}
	metricID := strings.TrimSpace(*id)
	if metricID == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --id <METRIC_ID>"))
		return 2
	}
	if mode == "add" && strings.TrimSpace(*name) == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("新增指标必须提供 --name <NAME>"))
		return 2
	}
	req := okr.UpsertMetricRequest{
		ID:          metricID,
		Name:        strings.TrimSpace(*name),
		Source:      strings.TrimSpace(*source),
		ClearTarget: *clearTarget,
		WidgetID:    strings.TrimSpace(*widgetID),
		ChartType:   strings.TrimSpace(*chartType),
		Group:       strings.TrimSpace(*group),
	}
	if provided["unit"] {
		v := strings.TrimSpace(*unit)
		req.Unit = &v
	}
	if provided["repo"] {
		v := strings.TrimSpace(*repo)
		req.Repo = &v
	}
	if provided["field"] {
		v := strings.TrimSpace(*field)
		req.Field = &v
	}
	if provided["target"] {
		v, err := strconv.ParseFloat(strings.TrimSpace(*rawTarget), 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--target 必须为有效数字: %q", *rawTarget))
			return 2
		}
		req.Target = &v
	}
	if provided["direction"] {
		v := strings.TrimSpace(*direction)
		req.Direction = &v
	}
	if provided["description"] {
		v := strings.TrimSpace(*description)
		req.Description = &v
	}
	if provided["dashboard"] {
		v := *includeDashboard
		req.IncludeInDashboard = &v
	}

	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	res, err := client.UpsertMetric(projectID, req)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_METRIC_UPSERT_FAILED", err)
		return 1
	}
	if err := renderMetricMutation(out, res, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runMetricRemove(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr metric remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	id := fs.String("id", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("metric remove", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}
	metricID := strings.TrimSpace(*id)
	if metricID == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --id <METRIC_ID>"))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	w, err := client.DeleteMetric(projectID, metricID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_METRIC_DELETE_FAILED", err)
		return 1
	}
	if *asJSON {
		if err := encodeJSON(out, map[string]any{"projectId": projectID, "revision": w.Revision, "deletedMetricId": metricID}); err != nil {
			writeError(out, stderr, true, "CLI_OUTPUT_FAILED", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(out, "已删除指标 %s（历史观测已保留），修订 r%d\n", metricID, w.Revision)
	return 0
}

func runDashboard(args []string, out, stderr io.Writer) int {
	if len(args) == 0 || clihelp.IsHelp(args[0]) {
		if len(args) > 1 && args[0] == "help" {
			topic := "dashboard " + strings.Join(args[1:], " ")
			if RenderHelp(topic, out) {
				return 0
			}
			fmt.Fprintf(stderr, "未知 okr dashboard 帮助主题 %q；使用 roami okr dashboard --help 查看命令\n", args[1])
			return 2
		}
		RenderHelp("dashboard", out)
		return 0
	}
	switch args[0] {
	case "show":
		return runDashboardShow(args[1:], out, stderr)
	case "add":
		return runDashboardUpsert("add", args[1:], out, stderr)
	case "update":
		return runDashboardUpsert("update", args[1:], out, stderr)
	case "remove", "delete":
		return runDashboardRemove(args[1:], out, stderr)
	default:
		fmt.Fprintf(stderr, "未知 okr dashboard 命令 %q；使用 roami okr dashboard --help 查看命令\n", args[0])
		return 2
	}
}

func runDashboardShow(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr dashboard show", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("dashboard show", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	view, err := client.GetDashboardSpec(projectID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_REQUEST_FAILED", err)
		return 1
	}
	if err := renderDashboardShow(out, view, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runDashboardUpsert(mode string, args []string, out, stderr io.Writer) int {
	helpTopic := "dashboard " + mode
	fs := flag.NewFlagSet("okr "+helpTopic, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	id := fs.String("id", "", "")
	widgetType := fs.String("type", "", "")
	title := fs.String("title", "", "")
	metricsCSV := fs.String("metrics", "", "")
	krsCSV := fs.String("krs", "", "")
	keyResultsCSV := fs.String("key-results", "", "")
	chartType := fs.String("chart", "", "")
	group := fs.String("group", "", "")
	order := fs.Int("order", 0, "")
	description := fs.String("description", "", "")
	addHTMLMetrics := fs.String("add-metrics", "", "")
	removeHTMLMetrics := fs.String("remove-metrics", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp(helpTopic, out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	provided := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })

	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}

	// Schema 2 HTML dashboard metric allowlist mode when --add-metrics or --remove-metrics is provided.
	if provided["add-metrics"] || provided["remove-metrics"] {
		for _, incompatible := range []string{"id", "type", "title", "metrics", "krs", "key-results", "chart", "group", "order", "description"} {
			if provided[incompatible] {
				writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--add-metrics/--remove-metrics 为 HTML 看板参数，不能与 Schema1 组件参数 --%s 同时使用", incompatible))
				return 2
			}
		}
		addList := parseCSVList(*addHTMLMetrics)
		removeList := parseCSVList(*removeHTMLMetrics)
		if len(addList) == 0 && len(removeList) == 0 {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--add-metrics/--remove-metrics 至少需要提供一个指标 ID"))
			return 2
		}
		client, err := connectAPI(*server)
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
			return 1
		}
		w, err := client.UpdateHTMLDashboardMetrics(projectID, addList, removeList)
		if err != nil {
			writeError(out, stderr, *asJSON, "OKR_DASHBOARD_UPDATE_FAILED", err)
			return 1
		}
		if *asJSON {
			if err := encodeJSON(out, map[string]any{"projectId": projectID, "revision": w.Revision, "dashboard": w.Dashboard}); err != nil {
				writeError(out, stderr, true, "CLI_OUTPUT_FAILED", err)
				return 1
			}
			return 0
		}
		fmt.Fprintf(out, "已更新 HTML 看板指标白名单（共 %d 项），修订 r%d\n", len(w.Dashboard.HTML.MetricIDs), w.Revision)
		return 0
	}

	if provided["krs"] && provided["key-results"] {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--krs 与 --key-results 不能同时使用"))
		return 2
	}

	widgetID := strings.TrimSpace(*id)
	if widgetID == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --id <WIDGET_ID>（或对 HTML 看板提供 --add-metrics/--remove-metrics）"))
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}

	var widget okr.DashboardWidget
	if mode == "update" {
		view, err := client.GetDashboardSpec(projectID)
		if err != nil {
			writeError(out, stderr, *asJSON, "OKR_REQUEST_FAILED", err)
			return 1
		}
		if view.Dashboard.HTML != nil {
			writeError(out, stderr, *asJSON, "OKR_DASHBOARD_UPDATE_FAILED", fmt.Errorf("项目使用 Schema2 HTML 看板，请使用 --add-metrics/--remove-metrics 调整指标白名单"))
			return 1
		}
		found := false
		for _, existing := range view.Dashboard.Widgets {
			if existing.ID == widgetID {
				widget = existing
				found = true
				break
			}
		}
		if !found {
			writeError(out, stderr, *asJSON, "OKR_WIDGET_NOT_FOUND", fmt.Errorf("未找到看板组件 %q（新增组件请使用 roami okr dashboard add）", widgetID))
			return 1
		}
		if provided["type"] {
			wType := strings.TrimSpace(*widgetType)
			if wType == "" {
				writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--type 不能为空"))
				return 2
			}
			widget.Type = wType
		}
		if provided["title"] {
			widget.Title = strings.TrimSpace(*title)
		}
		if provided["metrics"] {
			widget.MetricIDs = parseCSVList(*metricsCSV)
		}
		if provided["krs"] {
			widget.KeyResultIDs = parseCSVList(*krsCSV)
		} else if provided["key-results"] {
			widget.KeyResultIDs = parseCSVList(*keyResultsCSV)
		}
		if provided["chart"] {
			widget.ChartType = strings.TrimSpace(*chartType)
		}
		if provided["group"] {
			widget.Group = strings.TrimSpace(*group)
		}
		if provided["order"] {
			widget.Order = *order
		}
		if provided["description"] {
			widget.Description = strings.TrimSpace(*description)
		}
	} else {
		wType := strings.TrimSpace(*widgetType)
		if wType == "" {
			wType = "metricTrend"
		}
		var krIDs []string
		if provided["key-results"] {
			krIDs = parseCSVList(*keyResultsCSV)
		} else {
			krIDs = parseCSVList(*krsCSV)
		}
		widget = okr.DashboardWidget{
			ID:           widgetID,
			Type:         wType,
			Title:        strings.TrimSpace(*title),
			MetricIDs:    parseCSVList(*metricsCSV),
			KeyResultIDs: krIDs,
			ChartType:    strings.TrimSpace(*chartType),
			Group:        strings.TrimSpace(*group),
			Order:        *order,
			Description:  strings.TrimSpace(*description),
		}
	}

	res, err := client.UpsertDashboardWidget(projectID, widget)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_DASHBOARD_UPDATE_FAILED", err)
		return 1
	}
	if err := renderDashboardWidgetMutation(out, res, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runDashboardRemove(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr dashboard remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	id := fs.String("id", "", "")
	metricsCSV := fs.String("metrics", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("dashboard remove", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	removeMetrics := parseCSVList(*metricsCSV)
	if len(removeMetrics) > 0 {
		if strings.TrimSpace(*id) != "" {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--metrics 不能与 --id 同时使用"))
			return 2
		}
		w, err := client.UpdateHTMLDashboardMetrics(projectID, nil, removeMetrics)
		if err != nil {
			writeError(out, stderr, *asJSON, "OKR_DASHBOARD_DELETE_FAILED", err)
			return 1
		}
		if *asJSON {
			if err := encodeJSON(out, map[string]any{"projectId": projectID, "revision": w.Revision, "dashboard": w.Dashboard}); err != nil {
				writeError(out, stderr, true, "CLI_OUTPUT_FAILED", err)
				return 1
			}
			return 0
		}
		fmt.Fprintf(out, "已从 HTML 看板白名单移除指标（剩余 %d 项），修订 r%d\n", len(w.Dashboard.HTML.MetricIDs), w.Revision)
		return 0
	}

	widgetID := strings.TrimSpace(*id)
	if widgetID == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --id <WIDGET_ID>（或 --metrics <ID1,ID2> 移除 HTML 看板指标）"))
		return 2
	}
	w, err := client.DeleteDashboardWidget(projectID, widgetID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_DASHBOARD_DELETE_FAILED", err)
		return 1
	}
	if *asJSON {
		if err := encodeJSON(out, map[string]any{"projectId": projectID, "revision": w.Revision, "deletedWidgetId": widgetID}); err != nil {
			writeError(out, stderr, true, "CLI_OUTPUT_FAILED", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(out, "已删除看板组件 %s，修订 r%d\n", widgetID, w.Revision)
	return 0
}

func runSync(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr sync", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("sync", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	current, err := client.GetWorkspace(projectID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_REQUEST_FAILED", err)
		return 1
	}
	var rev int64
	if current != nil {
		rev = current.Revision
	}
	synced, err := client.SyncWorkspace(projectID, rev)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_SYNC_FAILED", err)
		return 1
	}
	view := buildShowView(projectID, synced)
	view.Synced = true
	if err := renderUpdate(out, view, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runValidate(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr validate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	strict := fs.Bool("strict", false, "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("validate", out)
		return 0
	}
	if err := fs.Parse(flags); err != nil {
		writeError(out, stderr, hasJSONFlag(args), "CLI_INVALID_ARGS", err)
		return 2
	}
	if len(positional) > 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("多余参数: %s", strings.Join(positional, " ")))
		return 2
	}
	projectID, err := resolveProjectID(*project)
	if err != nil {
		writeError(out, stderr, *asJSON, "MISSING_PROJECT_ID", err)
		return 2
	}
	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	report, err := client.ValidateWorkspace(projectID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_VALIDATE_FAILED", err)
		return 1
	}
	if err := renderValidate(out, report, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	if !report.Valid || (*strict && report.PendingChanges) {
		return 1
	}
	return 0
}

func renderMetricList(out io.Writer, view *okr.DashboardView, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, view.Metrics)
	}
	fmt.Fprintf(out, "项目: %s  修订: r%d  指标数: %d\n\n", view.ProjectID, view.Revision, len(view.Metrics))
	if len(view.Metrics) == 0 {
		_, err := fmt.Fprintln(out, "暂无指标定义")
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "ID\t名称\t来源\t目标\t最新值\t日期\t点数")
	for _, s := range view.Metrics {
		target := "-"
		if s.Metric.Target != nil {
			target = formatValueWithUnit(*s.Metric.Target, s.Metric.Unit)
			if s.Metric.Direction != "" {
				target += " (" + s.Metric.Direction + ")"
			}
		}
		latestVal, latestDate := "-", "-"
		if s.Latest != nil {
			latestVal = formatValueWithUnit(s.Latest.Value, s.Metric.Unit)
			latestDate = s.Latest.Date
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%s\t%d\n",
			s.Metric.ID, s.Metric.Name, s.Metric.Source, target, latestVal, latestDate, len(s.Points))
	}
	return table.Flush()
}

func renderMetricMutation(out io.Writer, res *okr.MetricMutationResult, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, res)
	}
	action := "已更新指标"
	if res.Created {
		action = "已新增指标"
	}
	_, err := fmt.Fprintf(out, "%s: %s (%s，单位: %s，来源: %s)，修订 r%d\n",
		action, res.Metric.ID, res.Metric.Name, res.Metric.Unit, res.Metric.Source, res.Revision)
	return err
}

func renderMetricRecordBatch(out io.Writer, res *okr.RecordMetricsBatchResult, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, res)
	}
	_, err := fmt.Fprintf(out, "批量写入完成：新增 %d 条，幂等去重 %d 条，修订 r%d\n",
		res.RecordedCount, res.DeduplicatedCount, res.Revision)
	return err
}

func renderDashboardShow(out io.Writer, view *okr.DashboardView, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, view)
	}
	mode := "widgets (schema1)"
	if view.Dashboard.HTML != nil {
		mode = "html (schema2)"
	}
	fmt.Fprintf(out, "项目: %s  修订: r%d  周期: %s ~ %s  模式: %s\n",
		view.ProjectID, view.Revision, view.StartDate, view.EndDate, mode)
	if view.DashboardDigest != "" {
		fmt.Fprintf(out, "HTML 摘要: %s\n", view.DashboardDigest)
	}
	if view.PendingChanges {
		fmt.Fprintln(out, "提示: .roami/okr/ 存在未同步的本地文件变更（运行 roami okr validate 查看详情）")
	}
	if view.Dashboard.HTML != nil {
		fmt.Fprintf(out, "\nHTML 入口: %s\n允许指标 (%d): %s\n",
			view.Dashboard.HTML.Entry, len(view.Dashboard.HTML.MetricIDs), strings.Join(view.Dashboard.HTML.MetricIDs, ", "))
	} else {
		fmt.Fprintln(out, "\n看板组件:")
		table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "ID\t类型\t标题\t图表\t分组\t顺序\t绑定指标/KR")
		for _, w := range view.Dashboard.Widgets {
			title := w.Title
			if title == "" {
				title = "-"
			}
			chart := w.ChartType
			if chart == "" {
				chart = "-"
			}
			group := w.Group
			if group == "" {
				group = "-"
			}
			refs := "全部"
			if len(w.MetricIDs) > 0 {
				refs = strings.Join(w.MetricIDs, ",")
			} else if len(w.KeyResultIDs) > 0 {
				refs = strings.Join(w.KeyResultIDs, ",")
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", w.ID, w.Type, title, chart, group, w.Order, refs)
		}
		if err := table.Flush(); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "\n指标数据:")
	mTable := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(mTable, "ID\t名称\t最新值\t日期\t数据点数")
	for _, s := range view.Metrics {
		val, date := "-", "-"
		if s.Latest != nil {
			val = formatValueWithUnit(s.Latest.Value, s.Metric.Unit)
			date = s.Latest.Date
		}
		fmt.Fprintf(mTable, "%s\t%s\t%s\t%s\t%d\n", s.Metric.ID, s.Metric.Name, val, date, len(s.Points))
	}
	return mTable.Flush()
}

func renderDashboardWidgetMutation(out io.Writer, res *okr.DashboardWidgetMutationResult, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, res)
	}
	action := "已更新看板组件"
	if res.Created {
		action = "已新增看板组件"
	}
	_, err := fmt.Fprintf(out, "%s: %s (type=%s)，修订 r%d\n", action, res.Widget.ID, res.Widget.Type, res.Revision)
	return err
}

func renderValidate(out io.Writer, report *okr.ValidationReport, asJSON bool) error {
	if asJSON {
		return encodeJSON(out, report)
	}
	if !report.Configured && report.Valid && len(report.Issues) == 0 {
		_, err := fmt.Fprintf(out, "项目 %s 尚未配置 OKR\n", report.ProjectID)
		return err
	}
	status := "通过"
	if !report.Valid {
		status = "失败"
	} else if report.PendingChanges {
		status = "通过（存在未同步本地变更）"
	}
	fmt.Fprintf(out, "校验结果: %s  项目: %s  修订: r%d  看板模式: %s  指标: %d  观测: %d\n",
		status, report.ProjectID, report.Revision, report.DashboardMode, report.MetricCount, report.ObservationCount)
	if len(report.Issues) == 0 {
		_, err := fmt.Fprintln(out, "未发现问题。")
		return err
	}
	fmt.Fprintln(out, "\n诊断项:")
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "级别\t代码\t路径\t说明")
	for _, issue := range report.Issues {
		p := issue.Path
		if p == "" {
			p = "-"
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\n", issue.Severity, issue.Code, p, issue.Message)
	}
	return table.Flush()
}
