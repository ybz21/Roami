package okrcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/okr"
)

const maxUpdateFileBytes = 1 << 20

// Run executes `roami okr <subcommand> ...` and returns a process exit code.
func Run(args []string) int {
	return run(args, os.Stdin, os.Stdout, os.Stderr, time.Now)
}

func run(args []string, stdin io.Reader, out, stderr io.Writer, now func() time.Time) int {
	if len(args) == 0 {
		RenderHelp("", out)
		return 0
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		topic := ""
		if args[0] == "help" && len(args) > 1 {
			topic = strings.Join(args[1:], " ")
		}
		if RenderHelp(topic, out) {
			return 0
		}
		fmt.Fprintf(stderr, "未知 okr 帮助主题 %q；使用 roami okr --help 查看命令\n", topic)
		return 2
	}
	if len(args) > 1 && args[len(args)-1] == "help" {
		if RenderHelp(strings.Join(args[:len(args)-1], " "), out) {
			return 0
		}
	}

	switch args[0] {
	case "show":
		return runShow(args[1:], out, stderr)
	case "dashboard":
		return runDashboard(args[1:], out, stderr)
	case "metric":
		return runMetric(args[1:], stdin, out, stderr, now)
	case "update":
		return runUpdate(args[1:], stdin, out, stderr)
	case "sync":
		return runSync(args[1:], out, stderr)
	case "validate":
		return runValidate(args[1:], out, stderr)
	default:
		fmt.Fprintf(stderr, "未知 okr 命令 %q；使用 roami okr --help 查看命令\n", args[0])
		return 2
	}
}

func resolveProjectID(flagValue string) (string, error) {
	if id := strings.TrimSpace(flagValue); id != "" {
		return id, nil
	}
	if envID := strings.TrimSpace(os.Getenv("ROAMI_PROJECT_ID")); envID != "" {
		return envID, nil
	}
	return "", fmt.Errorf("缺少项目 ID：请传入 --project <ID> 或设置环境变量 ROAMI_PROJECT_ID")
}

func splitFlagsAndPositional(fs *flag.FlagSet, args []string) (flags, positional []string, wantHelp bool) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return flags, append(positional, args[i+1:]...), wantHelp
		}
		if arg == "-h" || arg == "--help" {
			return flags, positional, true
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			positional = append(positional, arg)
			continue
		}
		flags = append(flags, arg)
		name, _, assigned := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		f := fs.Lookup(name)
		if f == nil || assigned {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags, positional, false
}

func hasJSONFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--json" || arg == "-json" || arg == "--json=true" || arg == "-json=true" {
			return true
		}
	}
	return false
}

func runShow(args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr show", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("show", out)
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
	w, err := client.GetWorkspace(projectID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_REQUEST_FAILED", err)
		return 1
	}
	if err := renderShow(out, buildShowView(projectID, w), *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func runMetric(args []string, stdin io.Reader, out, stderr io.Writer, now func() time.Time) int {
	if len(args) == 0 || clihelp.IsHelp(args[0]) {
		if len(args) > 1 && args[0] == "help" {
			topic := "metric " + strings.Join(args[1:], " ")
			if RenderHelp(topic, out) {
				return 0
			}
			fmt.Fprintf(stderr, "未知 okr metric 帮助主题 %q；使用 roami okr metric --help 查看命令\n", args[1])
			return 2
		}
		RenderHelp("metric", out)
		return 0
	}
	switch args[0] {
	case "list":
		return runMetricList(args[1:], out, stderr)
	case "read":
		return runMetricRead(args[1:], out, stderr, now)
	case "record":
		return runMetricRecord(args[1:], stdin, out, stderr, now)
	case "add":
		return runMetricUpsert("add", args[1:], out, stderr)
	case "update":
		return runMetricUpsert("update", args[1:], out, stderr)
	case "remove", "delete":
		return runMetricRemove(args[1:], out, stderr)
	default:
		fmt.Fprintf(stderr, "未知 okr metric 命令 %q；使用 roami okr metric --help 查看命令\n", args[0])
		return 2
	}
}

func runMetricRead(args []string, out, stderr io.Writer, now func() time.Time) int {
	fs := flag.NewFlagSet("okr metric read", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	metricID := fs.String("metric", "", "")
	days := fs.Int("days", 0, "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("metric read", out)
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
	if *days < 0 {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--days 必须为正整数"))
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
	w, err := client.GetWorkspace(projectID)
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_REQUEST_FAILED", err)
		return 1
	}
	view, err := buildMetricReadView(projectID, w, strings.TrimSpace(*metricID), *days, now())
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_METRIC_NOT_FOUND", err)
		return 1
	}
	if err := renderMetricRead(out, view, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func cleanRelativeEvidencePath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "/") || strings.ContainsAny(trimmed, `\:%?#`) {
		return "", fmt.Errorf("--evidence 必须是项目内相对路径（不能为绝对路径或包含非法字符）")
	}
	cleaned := path.Clean(trimmed)
	if !fs.ValidPath(cleaned) || cleaned == "." {
		return "", fmt.Errorf("--evidence 必须是有效的项目内相对路径（不能包含 .. 逃逸）")
	}
	return cleaned, nil
}

func runMetricRecord(args []string, stdin io.Reader, out, stderr io.Writer, now func() time.Time) int {
	fs := flag.NewFlagSet("okr metric record", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	metricID := fs.String("metric", "", "")
	rawValue := fs.String("value", "", "")
	date := fs.String("date", "", "")
	evidence := fs.String("evidence", "", "")
	note := fs.String("note", "", "")
	batchPath := fs.String("batch", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("metric record", out)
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

	if trimmedBatch := strings.TrimSpace(*batchPath); trimmedBatch != "" {
		if provided["metric"] || provided["value"] || provided["date"] || provided["evidence"] || provided["note"] {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--batch 不能与单条指标参数 (--metric/--value/--date/--evidence/--note) 同时使用"))
			return 2
		}
		items, err := readBatchMetricRequests(trimmedBatch, stdin, now().In(shanghaiZone).Format(time.DateOnly))
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", err)
			return 2
		}
		client, err := connectAPI(*server)
		if err != nil {
			writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
			return 1
		}
		res, err := client.RecordMetricsBatch(projectID, items)
		if err != nil {
			writeError(out, stderr, *asJSON, "OKR_RECORD_FAILED", err)
			return 1
		}
		if err := renderMetricRecordBatch(out, res, *asJSON); err != nil {
			writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
			return 1
		}
		return 0
	}
	trimmedMetric := strings.TrimSpace(*metricID)
	if trimmedMetric == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --metric <ID>"))
		return 2
	}
	if !provided["value"] || strings.TrimSpace(*rawValue) == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --value <NUM>"))
		return 2
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(*rawValue), 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--value 必须为有效数字: %q", *rawValue))
		return 2
	}
	dateVal := strings.TrimSpace(*date)
	if dateVal == "" {
		dateVal = now().In(shanghaiZone).Format(time.DateOnly)
	} else {
		parsed, parseErr := time.Parse(time.DateOnly, dateVal)
		if parseErr != nil || parsed.Format(time.DateOnly) != dateVal {
			writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("--date 格式必须为 YYYY-MM-DD: %q", dateVal))
			return 2
		}
	}
	evidenceVal, err := cleanRelativeEvidencePath(*evidence)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", err)
		return 2
	}

	client, err := connectAPI(*server)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_CONNECT_FAILED", err)
		return 1
	}
	result, err := client.RecordMetric(projectID, okr.RecordMetricRequest{
		MetricID: trimmedMetric,
		Date:     dateVal,
		Value:    value,
		Evidence: evidenceVal,
		Note:     strings.TrimSpace(*note),
	})
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_RECORD_FAILED", err)
		return 1
	}
	if err := renderMetricRecord(out, result, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}

func readConfigJSONObject(filePath string, stdin io.Reader) (map[string]json.RawMessage, error) {
	var reader io.Reader = stdin
	if filePath != "-" {
		f, err := os.Open(filePath)
		if err != nil {
			return nil, fmt.Errorf("读取文件 %s 失败: %w", filePath, err)
		}
		defer f.Close()
		reader = f
	}
	raw, err := io.ReadAll(io.LimitReader(reader, maxUpdateFileBytes+1))
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("输入文件为空")
	}
	if len(raw) > maxUpdateFileBytes {
		return nil, fmt.Errorf("输入文件超过 1 MiB 限制")
	}
	if raw[0] != '{' {
		return nil, fmt.Errorf("okr.json 必须是单个 JSON 对象")
	}
	var payload map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&payload); err != nil {
		return nil, fmt.Errorf("解析 JSON 失败: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("okr.json 只能包含单个 JSON 对象")
	}
	if payload == nil {
		return nil, fmt.Errorf("okr.json 必须是有效的 JSON 对象")
	}
	return payload, nil
}

func isWorkspaceOKRFile(filePath string) bool {
	if filePath == "" || filePath == "-" {
		return false
	}
	cleaned := filepath.ToSlash(filepath.Clean(filePath))
	return cleaned == ".roami/okr/okr.json" || strings.HasSuffix(cleaned, "/.roami/okr/okr.json")
}

func runUpdate(args []string, stdin io.Reader, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("okr update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	project := fs.String("project", "", "")
	filePath := fs.String("file", "", "")
	server := fs.String("server", "", "")
	asJSON := fs.Bool("json", false, "")

	flags, positional, wantHelp := splitFlagsAndPositional(fs, args)
	if wantHelp {
		RenderHelp("update", out)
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
	trimmedFile := strings.TrimSpace(*filePath)
	if trimmedFile == "" {
		writeError(out, stderr, *asJSON, "CLI_INVALID_ARGS", fmt.Errorf("必须提供 --file <PATH>（或 --file - 从标准输入读取）"))
		return 2
	}
	payload, err := readConfigJSONObject(trimmedFile, stdin)
	if err != nil {
		writeError(out, stderr, *asJSON, "CLI_INVALID_INPUT", err)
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
	var currentRev int64
	if current != nil {
		currentRev = current.Revision
	}
	payload["revision"] = json.RawMessage(strconv.FormatInt(currentRev, 10))

	updated, err := client.SaveConfig(projectID, payload)
	synced := false
	if err != nil && isAPIErrorCode(err, "OKR_FILES_PENDING") {
		if isWorkspaceOKRFile(trimmedFile) {
			updated, err = client.SyncWorkspace(projectID, currentRev)
			synced = err == nil
		} else {
			err = errors.Join(err, fmt.Errorf("项目 .roami/okr/ 存在本地未同步变更；若需同步工作区文件请使用 --file .roami/okr/okr.json"))
		}
	}
	if err != nil {
		writeError(out, stderr, *asJSON, "OKR_UPDATE_FAILED", err)
		return 1
	}
	view := buildShowView(projectID, updated)
	view.Synced = synced
	if err := renderUpdate(out, view, *asJSON); err != nil {
		writeError(out, stderr, *asJSON, "CLI_OUTPUT_FAILED", err)
		return 1
	}
	return 0
}
