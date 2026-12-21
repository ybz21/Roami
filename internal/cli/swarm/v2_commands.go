package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/storage"
	swarmcore "github.com/ybz21/Roami/internal/swarm"
	"github.com/ybz21/Roami/internal/terminal/ui"
)

var (
	v2ShortSwarmID = regexp.MustCompile(`^sw-[a-z0-9]{8}$`)
	v2DurationDays = regexp.MustCompile(`^(\d+)d$`)
)

var v2OnlyCommands = map[string]bool{
	"whoami":         true,
	"tasks":          true,
	"task":           true,
	"submit":         true,
	"artifacts":      true,
	"artifact":       true,
	"slug":           true,
	"memory":         true,
	"cron":           true,
	"migrate-legacy": true,
}

var v2OnlyMemberActions = map[string]bool{
	"remove":      true,
	"rm":          true,
	"mission":     true,
	"switch":      true,
	"start":       true,
	"restart":     true,
	"stop":        true,
	"pause":       true,
	"resume":      true,
	"slug-rename": true,
}

var v1OnlyMemberActions = map[string]bool{
	"show":      true,
	"register":  true,
	"lifecycle": true,
	"rollover":  true,
	"inspect":   true,
}

var v2SharedCommands = map[string]bool{
	"ls":      true,
	"list":    true,
	"new":     true,
	"create":  true,
	"status":  true,
	"show":    true,
	"members": true,
	"member":  true,
	"say":     true,
	"inbox":   true,
	"chat":    true,
	"pause":   true,
	"resume":  true,
}

var v1OnlyFlags = map[string]bool{
	"key":               true,
	"revision":          true,
	"task-revision":     true,
	"run":               true,
	"goal":              true,
	"main-conversation": true,
	"delegation":        true,
	"follow":            true,
	"acceptance":        true,
	"depends-on":        true,
	"integration":       true,
	"member-id":         true,
	"duty":              true,
	"kind":              true,
	"message-key":       true,
	"reply-to":          true,
	"recipient-member":  true,
}

// shouldRouteV2 decides whether a `roami swarm ...` invocation should be handled by the v2 CLI.
// Explicit `roami swarm v2 ...`, v2-only subcommands, explicit v2 env/flags, 8-char v2 Swarm IDs,
// member mode (ROAMI_SWARM_ID + ROAMI_MEMBER_ID), or a detected local swarm-v2.sock route to v2,
// while preserving full backwards compatibility with legacy v1 commands and tests.
func shouldRouteV2(rt runtime.Runtime, args []string) bool {
	if len(args) == 0 {
		return isV2EnvActive() || findDefaultV2Socket(rt.HomeDir, rt.DataDir) != ""
	}
	first := args[0]
	if first == "v2" {
		return true
	}
	if first == "help" {
		if len(args) > 1 && (args[1] == "v2" || v2OnlyCommands[args[1]]) {
			return true
		}
		if len(args) > 2 && args[1] == "member" && v2OnlyMemberActions[args[2]] {
			return true
		}
		return false
	}
	if first == "--help" || first == "-h" {
		return false
	}
	if v2OnlyCommands[first] {
		return true
	}
	if first == "member" && len(args) > 1 {
		if v2OnlyMemberActions[args[1]] {
			return true
		}
		if v1OnlyMemberActions[args[1]] {
			return false
		}
	}
	if !v2SharedCommands[first] {
		return false
	}

	// Keep legacy help tests intact unless an explicit v2 signal is active.
	if hasHelpFlag(args[1:]) {
		return isV2EnvActive() || hasExplicitV2Flag(args[1:])
	}

	hasV2Flag := hasExplicitV2Flag(args[1:])
	hasV1Flag := hasLegacyOnlyFlag(args[1:])
	hasShortID := hasV2ShortIDArg(args[1:])
	hasLegacyID := hasLegacyManagedIDArg(args[1:])

	if hasV2Flag || hasShortID {
		return true
	}
	if hasV1Flag {
		return false
	}
	if strings.TrimSpace(os.Getenv(envSwarmSock)) != "" || strings.TrimSpace(os.Getenv(envSwarmAPI)) != "" {
		return true
	}
	if isMemberModeEnv() {
		return true
	}
	envSwarm := strings.TrimSpace(os.Getenv(envSwarmID))
	if v2ShortSwarmID.MatchString(envSwarm) {
		return !hasLegacyID
	}
	if envSwarm != "" && swarmcore.ValidateSwarmID(envSwarm) != nil {
		return false
	}
	if findDefaultV2Socket(rt.HomeDir, rt.DataDir) != "" {
		if hasLegacyID {
			return hasLocalV2SwarmArg(rt.HomeDir, rt.DataDir, args[1:])
		}
		if managedID.MatchString(envSwarm) {
			return hasLocalV2SwarmArg(rt.HomeDir, rt.DataDir, []string{envSwarm})
		}
		return true
	}
	return false
}

func isV2MigrateCommand(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if args[0] == "v2" {
		return len(args) > 1 && args[1] == "migrate-legacy"
	}
	return args[0] == "migrate-legacy"
}

func isMemberModeEnv() bool {
	return strings.TrimSpace(os.Getenv(envSwarmID)) != "" && strings.TrimSpace(os.Getenv(envMemberID)) != ""
}

func isV2EnvActive() bool {
	if strings.TrimSpace(os.Getenv(envSwarmSock)) != "" || strings.TrimSpace(os.Getenv(envSwarmAPI)) != "" {
		return true
	}
	if isMemberModeEnv() {
		return true
	}
	return v2ShortSwarmID.MatchString(strings.TrimSpace(os.Getenv(envSwarmID)))
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func hasExplicitV2Flag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "--") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		switch name {
		case "swarm", "as", "sock", "server", "unread", "no-mark-read", "project", "mine", "need-human", "no-need-human", "start", "no-start", "restart", "no-restart":
			return true
		}
	}
	return false
}

func hasLegacyOnlyFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if !strings.HasPrefix(arg, "--") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if v1OnlyFlags[name] {
			return true
		}
	}
	return false
}

func hasV2ShortIDArg(args []string) bool {
	for _, arg := range args {
		if v2ShortSwarmID.MatchString(arg) {
			return true
		}
	}
	return false
}

func hasLegacyManagedIDArg(args []string) bool {
	for _, arg := range args {
		if managedID.MatchString(arg) {
			return true
		}
	}
	return false
}

func hasLocalV2SwarmArg(homeDir, dataDir string, args []string) bool {
	paths, err := storage.ResolvePaths(homeDir, dataDir)
	if err != nil {
		return false
	}
	baseDirs := make([]string, 0, 2)
	baseDirs = appendUniqueString(baseDirs, paths.Data)
	if paths.Home != "" && filepath.Clean(paths.Home) != filepath.Clean(paths.Data) {
		baseDirs = appendUniqueString(baseDirs, paths.Home)
	}
	if len(baseDirs) == 0 {
		return false
	}
	for _, arg := range args {
		if !managedID.MatchString(arg) {
			continue
		}
		for _, baseDir := range baseDirs {
			if _, err := os.Stat(filepath.Join(baseDir, "swarms", arg, "swarm.db")); err == nil {
				return true
			}
		}
	}
	return false
}

type v2Options struct {
	args     []string
	values   map[string]string
	switches map[string]bool
	seen     map[string]bool
}

func parseV2Options(args []string, valueFlags, switchFlags string) (v2Options, error) {
	out := v2Options{
		values:   map[string]string{},
		switches: map[string]bool{},
		seen:     map[string]bool{},
	}
	valSet := map[string]bool{
		"swarm":  true,
		"as":     true,
		"sock":   true,
		"server": true,
	}
	swSet := map[string]bool{
		"json": true,
	}
	for _, name := range strings.Fields(valueFlags) {
		valSet[name] = true
	}
	for _, name := range strings.Fields(switchFlags) {
		swSet[name] = true
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out.args = append(out.args, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "--") {
			if strings.HasPrefix(arg, "-") && arg != "-" {
				return out, fmt.Errorf("unknown option: %s", arg)
			}
			out.args = append(out.args, arg)
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if swSet[name] {
			if hasVal {
				return out, fmt.Errorf("--%s does not take a value", name)
			}
			out.switches[name] = true
			out.seen[name] = true
			continue
		}
		if !valSet[name] {
			return out, fmt.Errorf("unknown option: --%s", name)
		}
		if !hasVal {
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return out, fmt.Errorf("value required: --%s", name)
			}
			val = args[i]
		}
		if out.seen[name] {
			return out, fmt.Errorf("duplicate option: --%s", name)
		}
		out.values[name] = val
		out.seen[name] = true
	}
	return out, nil
}

func (o v2Options) value(name string) string {
	return strings.TrimSpace(o.values[name])
}

func (o v2Options) rawValue(name string) string {
	return o.values[name]
}

func (o v2Options) has(name string) bool {
	return o.seen[name]
}

// RunV2WithClient executes a v2 command using an injected V2Client (primarily for unit tests).
func RunV2WithClient(ctx context.Context, client *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	return runV2(ctx, client, rt, args, w)
}

func runV2Command(ctx context.Context, rt runtime.Runtime, args []string, w io.Writer) error {
	return runV2(ctx, nil, rt, args, w)
}

func runV2(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) > 0 && args[0] == "v2" {
		args = args[1:]
	}
	if len(args) == 0 {
		if isMemberModeEnv() {
			args = []string{"whoami"}
		} else {
			args = []string{"ls"}
		}
	}
	cmd := args[0]
	rest := args[1:]

	if cmd == "help" || cmd == "--help" || cmd == "-h" {
		if cmd == "help" {
			if len(rest) > 0 && rest[0] == "v2" {
				rest = rest[1:]
			}
			return showV2Help(w, rest)
		}
		return showV2Help(w, nil)
	}
	if hasHelpFlag(rest) || (len(rest) > 0 && rest[len(rest)-1] == "help") {
		topic := []string{cmd}
		if (cmd == "task" || cmd == "cron" || cmd == "member" || cmd == "slug" || cmd == "memory" || cmd == "artifacts" || cmd == "artifact") && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") && rest[0] != "help" {
			topic = append(topic, rest[0])
		}
		return showV2Help(w, topic)
	}

	switch cmd {
	case "whoami":
		return runV2Whoami(ctx, injected, rt, rest, w)
	case "tasks":
		return runV2TasksList(ctx, injected, rt, rest, w)
	case "task":
		return runV2TaskGroup(ctx, injected, rt, rest, w)
	case "say":
		return runV2Say(ctx, injected, rt, rest, w)
	case "inbox":
		return runV2Inbox(ctx, injected, rt, rest, w)
	case "chat":
		return runV2Chat(ctx, injected, rt, rest, w)
	case "members":
		return runV2MembersList(ctx, injected, rt, rest, w)
	case "member":
		return runV2MemberGroup(ctx, injected, rt, rest, w)
	case "submit":
		return runV2Submit(ctx, injected, rt, rest, w)
	case "artifacts", "artifact":
		return runV2Artifacts(ctx, injected, rt, rest, w)
	case "slug":
		return runV2SlugGroup(ctx, injected, rt, rest, w)
	case "memory":
		return runV2MemoryGroup(ctx, injected, rt, rest, w)
	case "cron":
		return runV2CronGroup(ctx, injected, rt, rest, w)
	case "new", "create":
		return runV2New(ctx, injected, rt, rest, w)
	case "ls", "list":
		return runV2List(ctx, injected, rt, rest, w)
	case "status", "show":
		return runV2Status(ctx, injected, rt, rest, w)
	case "pause":
		return runV2PauseResume(ctx, injected, rt, rest, true, w)
	case "resume":
		return runV2PauseResume(ctx, injected, rt, rest, false, w)
	case "migrate-legacy":
		return runV2MigrateLegacy(rt, rest, w)
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: unknown swarm v2 command %q; use roami swarm v2 --help", cmd)
	}
}

func openV2Client(injected *V2Client, rt runtime.Runtime, opts v2Options, swarmID, memberID string) (*V2Client, func(), error) {
	if isMemberModeEnv() {
		envMember := stripAtPrefix(strings.TrimSpace(os.Getenv(envMemberID)))
		if asVal := stripAtPrefix(opts.value("as")); asVal != "" && !strings.EqualFold(asVal, envMember) {
			return nil, nil, fmt.Errorf("%w: member session is bound to %s, cannot impersonate %s via --as", swarmcore.ErrScopeMismatch, envMember, asVal)
		}
		memberID = envMember
	}
	if injected != nil {
		injected.WithIdentity(swarmID, memberID)
		return injected, func() {}, nil
	}
	client, err := ConnectV2Client(V2ClientConfig{
		SocketPath: opts.value("sock"),
		Server:     opts.value("server"),
		HomeDir:    rt.HomeDir,
		DataDir:    rt.DataDir,
		SwarmID:    swarmID,
		MemberID:   memberID,
	})
	if err != nil {
		return nil, nil, err
	}
	return client, client.Close, nil
}

func resolveV2SwarmID(opts v2Options, positional string) (string, error) {
	envID := strings.TrimSpace(os.Getenv(envSwarmID))
	id := opts.value("swarm")
	if id == "" && strings.TrimSpace(positional) != "" {
		id = strings.TrimSpace(positional)
	}
	if id == "" {
		id = envID
	}
	if id == "" {
		return "", fmt.Errorf("SWARM_INVALID_INPUT: swarm ID required (pass --swarm <id> or set %s)", envSwarmID)
	}
	if err := swarmcore.ValidateSwarmID(id); err != nil {
		return "", err
	}
	// Member-mode isolation: never let an agent cross into a different Swarm.
	if isMemberModeEnv() && id != envID {
		return "", fmt.Errorf("%w: member session is scoped to %s, cannot access %s", swarmcore.ErrScopeMismatch, envID, id)
	}
	return id, nil
}

func resolveV2MemberID(opts v2Options) string {
	if isMemberModeEnv() {
		return stripAtPrefix(strings.TrimSpace(os.Getenv(envMemberID)))
	}
	if m := opts.value("as"); m != "" {
		return stripAtPrefix(m)
	}
	return stripAtPrefix(strings.TrimSpace(os.Getenv(envMemberID)))
}

func stripAtPrefix(s string) string {
	return strings.TrimPrefix(strings.TrimSpace(s), "@")
}

func isV2JSON(opts v2Options) bool {
	return opts.switches["json"] || ui.AgentMode()
}

func normalizeV2Executor(raw string) (string, error) {
	exec := strings.ToLower(strings.TrimSpace(raw))
	if exec == "roami" {
		exec = "native"
	}
	if !swarmcore.SupportedExecutor(exec) {
		return "", fmt.Errorf("SWARM_INVALID_INPUT: unsupported executor %q (supported: %s)", raw, strings.Join(swarmcore.SupportedExecutors(), ", "))
	}
	return exec, nil
}

func validateV2TaskStatus(raw string) (swarmcore.TaskStatus, error) {
	s := swarmcore.TaskStatus(strings.ToLower(strings.TrimSpace(raw)))
	switch s {
	case swarmcore.TaskTodo, swarmcore.TaskDoing, swarmcore.TaskDone, swarmcore.TaskBlocked:
		return s, nil
	default:
		return "", fmt.Errorf("SWARM_INVALID_INPUT: invalid task status %q (expected todo|doing|done|blocked)", raw)
	}
}

func validateV2StatusFilter(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	parts := strings.Split(raw, ",")
	cleaned := make([]string, 0, len(parts))
	for _, p := range parts {
		s, err := validateV2TaskStatus(p)
		if err != nil {
			return "", err
		}
		cleaned = append(cleaned, string(s))
	}
	return strings.Join(cleaned, ","), nil
}

func parseDurationSeconds(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("SWARM_INVALID_INPUT: duration is required (e.g. 30m, 2h, 1d)")
	}
	if m := v2DurationDays.FindStringSubmatch(strings.ToLower(s)); len(m) == 2 {
		days, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("SWARM_INVALID_INPUT: invalid duration %q", raw)
		}
		return days * 86400, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("SWARM_INVALID_INPUT: invalid duration %q: %w", raw, err)
	}
	secs := int64(d / time.Second)
	if secs <= 0 {
		return 0, fmt.Errorf("SWARM_INVALID_INPUT: duration must be at least 1s")
	}
	return secs, nil
}

func takeOptionalSwarmPositional(opts v2Options, maxRest int) (string, []string, error) {
	if len(opts.args) == maxRest+1 && opts.value("swarm") == "" && swarmcore.ValidateSwarmID(opts.args[0]) == nil {
		return opts.args[0], opts.args[1:], nil
	}
	return "", opts.args, nil
}

func runV2Whoami(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	if memberID == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member identity required (pass --as <member> or set %s)", envMemberID)
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	snap, _, err := client.GetSwarm(ctx, swarmID)
	if err != nil {
		return err
	}
	var self *swarmcore.MemberView
	for i := range snap.Members {
		if snap.Members[i].ID == memberID {
			self = &snap.Members[i]
			break
		}
	}
	if self == nil {
		for i := range snap.Members {
			if strings.EqualFold(snap.Members[i].Name, memberID) {
				self = &snap.Members[i]
				break
			}
		}
	}
	if self == nil {
		return fmt.Errorf("%w: %s", swarmcore.ErrMemberMissing, memberID)
	}
	teammates := make([]swarmcore.MemberView, 0, len(snap.Members))
	for _, m := range snap.Members {
		if m.ID == self.ID || m.Retired {
			continue
		}
		teammates = append(teammates, m)
	}
	if isV2JSON(opts) {
		return writeJSON(w, map[string]any{
			"data": map[string]any{
				"swarm":     snap.Swarm,
				"self":      self,
				"teammates": teammates,
			},
		})
	}
	stateStr := "active"
	if snap.Swarm.Paused {
		stateStr = "paused"
	}
	fmt.Fprintf(w, "团队: %s (%s) [%s]\n", snap.Swarm.Name, snap.Swarm.ID, stateStr)
	if snap.Swarm.ProjectDir != "" {
		fmt.Fprintf(w, "目录: %s\n", snap.Swarm.ProjectDir)
	}
	fmt.Fprintf(w, "身份: %s (%s) | 角色: %s | 状态: %s\n", self.Name, self.ID, self.Role, fallbackRuntimeState(self.RuntimeState))
	fmt.Fprintf(w, "执行器: %s | 模型: %s | 主线版本: v%d\n", self.Executor, fallbackDash(self.Model), self.MissionVersion)
	if self.SessionID != "" {
		fmt.Fprintf(w, "会话: %s\n", self.SessionID)
	}
	if self.LastError != "" {
		fmt.Fprintf(w, "最近错误: %s\n", self.LastError)
	}
	fmt.Fprintln(w, "\n长久主线:")
	if strings.TrimSpace(self.Mission) == "" {
		fmt.Fprintln(w, "  (未设定)")
	} else {
		fmt.Fprintf(w, "  %s\n", strings.TrimSpace(self.Mission))
	}
	fmt.Fprintln(w, "\n队友:")
	if len(teammates) == 0 {
		fmt.Fprintln(w, "  (无其他活跃队友)")
	} else {
		for _, tm := range teammates {
			fmt.Fprintf(w, "  - %s (%s) [%s | %s/%s | %s]\n",
				tm.Name, tm.ID, tm.Role, tm.Executor, fallbackDash(tm.Model), fallbackRuntimeState(tm.RuntimeState))
		}
	}
	return nil
}

func runV2TasksList(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "status assignee to", "mine")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	assignee := stripAtPrefix(opts.value("assignee"))
	if to := stripAtPrefix(opts.value("to")); to != "" {
		if assignee != "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --assignee and --to")
		}
		assignee = to
	}
	if opts.switches["mine"] {
		if assignee != "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --mine with --assignee/--to")
		}
		if memberID == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --mine requires member identity (--as or %s)", envMemberID)
		}
		assignee = memberID
	}
	statusFilter, err := validateV2StatusFilter(opts.value("status"))
	if err != nil {
		return err
	}

	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	tasks, raw, err := client.ListTasks(ctx, swarmID, V2TaskFilter{
		Assignee: assignee,
		Status:   statusFilter,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if len(tasks) == 0 {
		fmt.Fprintln(w, "暂无任务")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tASSIGNEE\tVER\tHUMAN\tTITLE")
	for _, t := range tasks {
		humanFlag := "-"
		if t.NeedHuman {
			humanFlag = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\tv%d\t%s\t%s\n", t.ID, t.Status, fallbackDash(t.AssigneeMemberID), t.Version, humanFlag, t.Title)
	}
	return tw.Flush()
}

func runV2TaskGroup(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) == 0 {
		return showV2Help(w, []string{"task"})
	}
	action, rest := args[0], args[1:]
	switch action {
	case "ls", "list":
		return runV2TasksList(ctx, injected, rt, rest, w)
	case "add", "new", "create":
		return runV2TaskAdd(ctx, injected, rt, rest, w)
	case "update", "edit":
		return runV2TaskUpdate(ctx, injected, rt, rest, w)
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: unknown task subcommand %q (expected add|update|ls)", action)
	}
}

func runV2TaskAdd(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "to assignee desc description status", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: task title is required")
	}
	title := strings.TrimSpace(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	assignee := stripAtPrefix(opts.value("to"))
	if a := stripAtPrefix(opts.value("assignee")); a != "" {
		if assignee != "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --to and --assignee")
		}
		assignee = a
	}
	desc := opts.rawValue("desc")
	if d := opts.rawValue("description"); d != "" {
		if desc != "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --desc and --description")
		}
		desc = d
	}
	var status swarmcore.TaskStatus
	if opts.has("status") {
		status, err = validateV2TaskStatus(opts.value("status"))
		if err != nil {
			return err
		}
	}

	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	task, raw, err := client.CreateTask(ctx, swarmID, V2CreateTaskRequest{
		Title:            title,
		Description:      strings.TrimSpace(desc),
		AssigneeMemberID: assignee,
		Status:           status,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if task.AssigneeMemberID != "" {
		fmt.Fprintf(w, "已创建任务 %s [%s] @%s: %s\n", task.ID, task.Status, task.AssigneeMemberID, task.Title)
	} else {
		fmt.Fprintf(w, "已创建任务 %s [%s]: %s\n", task.ID, task.Status, task.Title)
	}
	return nil
}

func runV2TaskUpdate(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "title desc description status to assignee", "need-human no-need-human")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: task ID is required")
	}
	taskID := strings.TrimSpace(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	if opts.switches["need-human"] && opts.switches["no-need-human"] {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --need-human and --no-need-human")
	}

	req := V2UpdateTaskRequest{}
	changed := false
	if opts.has("title") {
		t := opts.value("title")
		req.Title = &t
		changed = true
	}
	if opts.has("desc") && opts.has("description") {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --desc and --description")
	}
	if opts.has("desc") {
		d := strings.TrimSpace(opts.rawValue("desc"))
		req.Description = &d
		changed = true
	} else if opts.has("description") {
		d := strings.TrimSpace(opts.rawValue("description"))
		req.Description = &d
		changed = true
	}
	if opts.has("to") && opts.has("assignee") {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --to and --assignee")
	}
	if opts.has("to") {
		a := stripAtPrefix(opts.value("to"))
		req.AssigneeMemberID = &a
		changed = true
	} else if opts.has("assignee") {
		a := stripAtPrefix(opts.value("assignee"))
		req.AssigneeMemberID = &a
		changed = true
	}
	if opts.has("status") {
		s, err := validateV2TaskStatus(opts.value("status"))
		if err != nil {
			return err
		}
		req.Status = &s
		changed = true
	}
	if opts.switches["need-human"] {
		v := true
		req.NeedHuman = &v
		changed = true
	} else if opts.switches["no-need-human"] {
		v := false
		req.NeedHuman = &v
		changed = true
	}
	if !changed {
		return fmt.Errorf("SWARM_INVALID_INPUT: provide at least one field to update (--status, --to, --title, --desc, --need-human)")
	}

	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	task, raw, err := client.UpdateTask(ctx, swarmID, taskID, req)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	suffix := ""
	if task.NeedHuman {
		suffix = " [需人工]"
	}
	fmt.Fprintf(w, "已更新任务 %s [%s] v%d%s: %s\n", task.ID, task.Status, task.Version, suffix, task.Title)
	return nil
}

func runV2Say(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "to", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: message text is required")
	}
	body := pos[0]
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	recipient := stripAtPrefix(opts.value("to"))

	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	msg, raw, err := client.SendMessage(ctx, swarmID, V2SendMessageRequest{
		Body:              body,
		RecipientMemberID: recipient,
		AuthorMemberID:    memberID,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if msg.RecipientMemberID != "" {
		fmt.Fprintf(w, "已发送私信 #%d → %s: %s\n", msg.ID, msg.RecipientMemberID, msg.Body)
	} else {
		fmt.Fprintf(w, "已发送群聊 #%d: %s\n", msg.ID, msg.Body)
	}
	return nil
}

func runV2Inbox(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "unread no-mark-read")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	if memberID == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member identity required (pass --as <member> or set %s)", envMemberID)
	}

	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	unreadOnly := opts.switches["unread"]
	markRead := !opts.switches["no-mark-read"]
	res, raw, err := client.PullInbox(ctx, swarmID, memberID, unreadOnly, markRead)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if len(res.Messages) == 0 {
		fmt.Fprintln(w, "没有待处理消息")
		return nil
	}
	for _, msg := range res.Messages {
		renderV2MessageLine(w, msg)
	}
	return nil
}

func runV2Chat(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "limit after before recipient to", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	filter := V2MessageFilter{Limit: 20}
	if opts.has("limit") {
		n, err := strconv.Atoi(opts.value("limit"))
		if err != nil || n < 1 || n > 200 {
			return fmt.Errorf("SWARM_INVALID_INPUT: --limit must be between 1 and 200")
		}
		filter.Limit = n
	}
	if opts.has("after") {
		n, err := strconv.ParseInt(opts.value("after"), 10, 64)
		if err != nil || n < 1 {
			return fmt.Errorf("SWARM_INVALID_INPUT: --after must be a positive integer")
		}
		filter.After = n
	}
	if opts.has("before") {
		n, err := strconv.ParseInt(opts.value("before"), 10, 64)
		if err != nil || n < 1 {
			return fmt.Errorf("SWARM_INVALID_INPUT: --before must be a positive integer")
		}
		filter.Before = n
	}
	if filter.After > 0 && filter.Before > 0 {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not combine --after and --before")
	}
	if opts.has("recipient") && opts.has("to") {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --recipient and --to")
	}
	if r := stripAtPrefix(opts.value("recipient")); r != "" {
		filter.Recipient = r
	} else if t := stripAtPrefix(opts.value("to")); t != "" {
		filter.Recipient = t
	}

	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	res, raw, err := client.ListMessages(ctx, swarmID, filter)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if len(res.Messages) == 0 {
		fmt.Fprintln(w, "暂无群聊消息")
		return nil
	}
	for _, msg := range res.Messages {
		renderV2MessageLine(w, msg)
	}
	return nil
}

func runV2MembersList(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "all")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	snap, _, err := client.GetSwarm(ctx, swarmID)
	if err != nil {
		return err
	}
	members := make([]swarmcore.MemberView, 0, len(snap.Members))
	for _, m := range snap.Members {
		if m.Retired && !opts.switches["all"] {
			continue
		}
		members = append(members, m)
	}
	if isV2JSON(opts) {
		return writeJSON(w, map[string]any{"data": members})
	}
	if len(members) == 0 {
		fmt.Fprintln(w, "暂无成员")
		return nil
	}
	return renderV2MembersTable(w, members)
}

func runV2MemberGroup(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) == 0 {
		return showV2Help(w, []string{"member"})
	}
	action, rest := args[0], args[1:]
	switch action {
	case "ls", "list":
		return runV2MembersList(ctx, injected, rt, rest, w)
	case "add":
		return runV2MemberAdd(ctx, injected, rt, rest, w)
	case "remove", "rm":
		return runV2MemberRemove(ctx, injected, rt, rest, w)
	case "mission":
		return runV2MemberMission(ctx, injected, rt, rest, w)
	case "switch":
		return runV2MemberSwitch(ctx, injected, rt, rest, w)
	case "start", "restart", "stop":
		return runV2MemberSession(ctx, injected, rt, action, rest, w)
	case "pause":
		return runV2MemberPause(ctx, injected, rt, rest, true, w)
	case "resume":
		return runV2MemberPause(ctx, injected, rt, rest, false, w)
	case "slug-rename":
		return runV2MemberSlugRename(ctx, injected, rt, rest, w)
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: unknown member subcommand %q (expected add|remove|mission|switch|start|restart|stop|slug-rename|ls)", action)
	}
}

func runV2MemberAdd(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "executor model role mission slug", "start no-start")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member name is required")
	}
	name := strings.TrimSpace(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	if opts.switches["start"] && opts.switches["no-start"] {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --start and --no-start")
	}
	execRaw := opts.value("executor")
	if execRaw == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: --executor is required")
	}
	executor, err := normalizeV2Executor(execRaw)
	if err != nil {
		return err
	}
	role := swarmcore.MemberRole(strings.ToLower(opts.value("role")))
	if role != "" && role != swarmcore.RoleMain && role != swarmcore.RoleMember {
		return fmt.Errorf("SWARM_INVALID_INPUT: --role must be main or member")
	}
	var startNow *bool
	if opts.switches["start"] {
		v := true
		startNow = &v
	} else if opts.switches["no-start"] {
		v := false
		startNow = &v
	}

	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	member, raw, err := client.AddMember(ctx, swarmID, V2AddMemberRequest{
		Name:     name,
		Slug:     opts.value("slug"),
		Role:     role,
		Mission:  strings.TrimSpace(opts.rawValue("mission")),
		Executor: executor,
		Model:    opts.value("model"),
		StartNow: startNow,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已添加成员 %s (%s, slug=%s) [%s | %s/%s | %s]\n",
		member.Name, member.ID, fallbackDash(member.Slug), member.Role, member.Executor, fallbackDash(member.Model), fallbackRuntimeState(member.RuntimeState))
	return nil
}

func runV2MemberSlugRename(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 2)
	if err != nil {
		return err
	}
	if len(pos) != 2 || strings.TrimSpace(pos[0]) == "" || strings.TrimSpace(pos[1]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: usage: roami swarm member slug-rename <member> <new-slug>")
	}
	memberRef := stripAtPrefix(pos[0])
	newSlug := strings.TrimSpace(pos[1])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	updated, raw, err := client.RenameMemberSlug(ctx, swarmID, memberRef, newSlug)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已更新成员 %s (%s) slug 为 %s\n", updated.Name, updated.ID, updated.Slug)
	return nil
}

func runV2SlugGroup(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) == 0 {
		return showV2Help(w, []string{"slug"})
	}
	action, rest := args[0], args[1:]
	switch action {
	case "rename":
		opts, err := parseV2Options(rest, "", "")
		if err != nil {
			return err
		}
		posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
		if err != nil {
			return err
		}
		if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: usage: roami swarm slug rename <new-slug>")
		}
		newSlug := strings.TrimSpace(pos[0])
		swarmID, err := resolveV2SwarmID(opts, posSwarm)
		if err != nil {
			return err
		}
		client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
		if err != nil {
			return err
		}
		defer closeFn()

		updated, raw, err := client.RenameSwarmSlug(ctx, swarmID, newSlug)
		if err != nil {
			return err
		}
		if isV2JSON(opts) {
			return writeJSON(w, raw)
		}
		fmt.Fprintf(w, "已更新团队 %s (%s) slug 为 %s\n", updated.Name, updated.ID, updated.Slug)
		return nil
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: unknown slug subcommand %q (expected rename)", action)
	}
}

func runV2MemberRemove(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member ID or name is required")
	}
	target := stripAtPrefix(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	raw, err := client.RemoveMember(ctx, swarmID, target)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已移除成员 %s\n", target)
	return nil
}

func runV2MemberMission(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "mission", "")
	if err != nil {
		return err
	}
	var posSwarm, target, mission string
	pos := opts.args
	if len(pos) >= 2 && opts.value("swarm") == "" && swarmcore.ValidateSwarmID(pos[0]) == nil {
		if opts.has("mission") && len(pos) == 2 {
			posSwarm, target = pos[0], stripAtPrefix(pos[1])
		} else if !opts.has("mission") && len(pos) == 3 {
			posSwarm, target, mission = pos[0], stripAtPrefix(pos[1]), strings.TrimSpace(pos[2])
		}
	}
	if target == "" {
		switch len(pos) {
		case 2:
			target, mission = stripAtPrefix(pos[0]), strings.TrimSpace(pos[1])
		case 1:
			target = stripAtPrefix(pos[0])
		default:
			return fmt.Errorf("SWARM_INVALID_INPUT: usage: roami swarm member mission <member> <mission>")
		}
	}
	if opts.has("mission") {
		mission = strings.TrimSpace(opts.rawValue("mission"))
	}
	if target == "" || mission == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member and mission text are required")
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	member, raw, err := client.UpdateMember(ctx, swarmID, target, V2UpdateMemberRequest{
		Mission: &mission,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已更新成员 %s (%s) 长久主线 (v%d)\n", member.Name, member.ID, member.MissionVersion)
	return nil
}

func runV2MemberSwitch(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "executor model mission", "restart no-restart")
	if err != nil {
		return err
	}
	if opts.switches["restart"] && opts.switches["no-restart"] {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --restart and --no-restart")
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	target := ""
	switch len(pos) {
	case 1:
		target = stripAtPrefix(pos[0])
	case 0:
		target = resolveV2MemberID(opts)
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: expected 1 member argument, got %d", len(pos))
	}
	if target == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member ID or name is required")
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}

	req := V2UpdateMemberRequest{}
	changed := false
	if opts.has("executor") {
		exec, err := normalizeV2Executor(opts.value("executor"))
		if err != nil {
			return err
		}
		req.Executor = &exec
		changed = true
	}
	if opts.has("model") {
		m := opts.value("model")
		req.Model = &m
		changed = true
	}
	if opts.has("mission") {
		m := strings.TrimSpace(opts.rawValue("mission"))
		req.Mission = &m
		changed = true
	}
	if !changed {
		return fmt.Errorf("SWARM_INVALID_INPUT: provide --executor, --model, or --mission to switch")
	}
	restart := true
	if opts.switches["no-restart"] {
		restart = false
	}
	req.Restart = &restart

	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	member, raw, err := client.UpdateMember(ctx, swarmID, target, req)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已热切换成员 %s (%s) → %s/%s [%s]\n",
		member.Name, member.ID, member.Executor, fallbackDash(member.Model), fallbackRuntimeState(member.RuntimeState))
	return nil
}

func runV2MemberSession(ctx context.Context, injected *V2Client, rt runtime.Runtime, action string, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	target := ""
	switch len(pos) {
	case 1:
		target = stripAtPrefix(pos[0])
	case 0:
		target = resolveV2MemberID(opts)
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: expected 1 member argument, got %d", len(pos))
	}
	if target == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member ID or name is required")
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	member, raw, err := client.ControlMemberSession(ctx, swarmID, target, action)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "成员 %s (%s) 会话已执行 %s [%s]\n",
		member.Name, member.ID, action, fallbackRuntimeState(member.RuntimeState))
	return nil
}

func runV2MemberPause(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, pause bool, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: member ID or name is required")
	}
	target := stripAtPrefix(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	member, raw, err := client.UpdateMember(ctx, swarmID, target, V2UpdateMemberRequest{Paused: &pause})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	verb := "恢复"
	if pause {
		verb = "暂停"
	}
	fmt.Fprintf(w, "已%s成员 %s (%s)\n", verb, member.Name, member.ID)
	return nil
}

func runV2Submit(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "file summary task kind", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: unexpected arguments: %v", opts.args)
	}
	filePath := opts.value("file")
	if filePath == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: --file is required")
	}
	summary := opts.value("summary")
	if summary == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: --summary is required")
	}
	kind := opts.value("kind")
	if kind != "" {
		if _, err := swarmcore.NormalizeArtifactKind(kind); err != nil {
			return err
		}
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	res, raw, err := client.SubmitArtifact(ctx, swarmID, V2SubmitArtifactRequest{
		TaskID:   opts.value("task"),
		MemberID: memberID,
		Path:     filePath,
		Summary:  summary,
		Kind:     kind,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已登记产物 %s [%s v%d]: %s (%d B) — %s\n", res.ID, fallbackDash(res.Kind), res.Revision, res.Path, res.Bytes, res.Summary)
	for _, warn := range res.Warnings {
		fmt.Fprintf(w, "警告: %s\n", warn)
	}
	return nil
}

func runV2Artifacts(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "ls", "list":
			return runV2ArtifactsList(ctx, injected, rt, args[1:], w)
		case "archive":
			return runV2ArtifactsArchive(ctx, injected, rt, args[1:], true, w)
		case "unarchive":
			return runV2ArtifactsArchive(ctx, injected, rt, args[1:], false, w)
		case "rm", "remove", "delete":
			return runV2ArtifactsDelete(ctx, injected, rt, args[1:], w)
		}
	}
	return runV2ArtifactsList(ctx, injected, rt, args, w)
}

func runV2ArtifactsList(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "task kind archived limit", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	filter := V2ArtifactFilter{
		TaskID:   opts.value("task"),
		Kind:     opts.value("kind"),
		Archived: opts.value("archived"),
	}
	if opts.has("limit") {
		n, err := strconv.Atoi(opts.value("limit"))
		if err != nil || n < 1 || n > 200 {
			return fmt.Errorf("SWARM_INVALID_INPUT: --limit must be between 1 and 200")
		}
		filter.Limit = n
	}

	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	items, raw, err := client.ListArtifacts(ctx, swarmID, filter)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if len(items) == 0 {
		fmt.Fprintln(w, "暂无产物")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tKIND\tREV\tTASK\tMEMBER\tBYTES\tPATH\tSUMMARY")
	for _, a := range items {
		rev := a.Revision
		if rev <= 0 {
			rev = 1
		}
		fmt.Fprintf(tw, "%s\t%s\tv%d\t%s\t%s\t%d\t%s\t%s\n",
			a.ID, fallbackDash(a.Kind), rev, fallbackDash(a.TaskID), fallbackDash(a.MemberName), a.Bytes, a.Path, a.Summary)
	}
	return tw.Flush()
}

func runV2ArtifactsArchive(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, archived bool, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		action := "archive"
		if !archived {
			action = "unarchive"
		}
		return fmt.Errorf("SWARM_INVALID_INPUT: usage: roami swarm artifacts %s <artifact-id>", action)
	}
	artifactID := strings.TrimSpace(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	updated, raw, err := client.ArchiveArtifact(ctx, swarmID, artifactID, archived)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if archived {
		fmt.Fprintf(w, "已归档产物 %s (%s)\n", updated.ID, updated.Path)
	} else {
		fmt.Fprintf(w, "已取消归档产物 %s (%s)\n", updated.ID, updated.Path)
	}
	return nil
}

func runV2ArtifactsDelete(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: usage: roami swarm artifacts rm <artifact-id>")
	}
	artifactID := strings.TrimSpace(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	raw, err := client.DeleteArtifact(ctx, swarmID, artifactID)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已移除产物记录 %s（磁盘文件保留）\n", artifactID)
	return nil
}

func runV2MemoryGroup(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) == 0 {
		return showV2Help(w, []string{"memory"})
	}
	action, rest := args[0], args[1:]
	switch action {
	case "read":
		return runV2MemoryRead(ctx, injected, rt, rest, w)
	case "write":
		return runV2MemoryWrite(ctx, injected, rt, rest, w)
	case "append":
		return runV2MemoryAppend(ctx, injected, rt, rest, w)
	case "compact":
		return runV2MemoryCompact(ctx, injected, rt, rest, w)
	case "status":
		return runV2MemoryStatus(ctx, injected, rt, rest, w)
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: unknown memory subcommand %q (expected read|write|append|compact|status)", action)
	}
}

func runV2MemoryRead(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "scope member", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: unexpected arguments: %v", opts.args)
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	doc, raw, err := client.ReadMemory(ctx, swarmID, opts.value("scope"), stripAtPrefix(opts.value("member")))
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if !doc.Exists {
		fmt.Fprintf(w, "%s 尚未创建\n", doc.Path)
		return nil
	}
	fmt.Fprint(w, doc.Content)
	if !strings.HasSuffix(doc.Content, "\n") {
		fmt.Fprintln(w)
	}
	return nil
}

func runV2MemoryWrite(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "scope member content file expected-sha256", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: unexpected arguments: %v", opts.args)
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	content := opts.rawValue("content")
	if f := opts.value("file"); f != "" {
		var data []byte
		if f == "-" {
			data, err = io.ReadAll(os.Stdin)
		} else {
			data, err = os.ReadFile(f)
		}
		if err != nil {
			return fmt.Errorf("SWARM_INVALID_INPUT: read --file %q: %w", f, err)
		}
		content = string(data)
	} else if !opts.has("content") {
		return fmt.Errorf("SWARM_INVALID_INPUT: either --content or --file is required")
	}

	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	doc, raw, err := client.WriteMemory(ctx, swarmID, swarmcore.WriteMemoryRequest{
		Scope:          opts.value("scope"),
		MemberRef:      stripAtPrefix(opts.value("member")),
		Content:        content,
		ExpectedSHA256: opts.value("expected-sha256"),
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已写入 %s (%d B, %d 行, sha256=%s)\n", doc.Path, doc.Bytes, doc.Lines, doc.SHA256[:12])
	if doc.Compacted && doc.ArchivedTo != "" {
		fmt.Fprintf(w, "已自动滚动归档至 %s\n", doc.ArchivedTo)
	}
	return nil
}

func runV2MemoryAppend(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "scope member section entry expected-sha256", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	entryText := strings.TrimSpace(opts.rawValue("entry"))
	if entryText == "" && len(pos) == 1 {
		entryText = strings.TrimSpace(pos[0])
	}
	if entryText == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: append entry text is required (pass positional text or --entry)")
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	doc, raw, err := client.AppendMemory(ctx, swarmID, swarmcore.AppendMemoryRequest{
		Scope:          opts.value("scope"),
		MemberRef:      stripAtPrefix(opts.value("member")),
		Section:        opts.value("section"),
		Entry:          entryText,
		ExpectedSHA256: opts.value("expected-sha256"),
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已追加到 %s (%d B, %d 行)\n", doc.Path, doc.Bytes, doc.Lines)
	if doc.Compacted && doc.ArchivedTo != "" {
		fmt.Fprintf(w, "已自动滚动归档至 %s\n", doc.ArchivedTo)
	}
	return nil
}

func runV2MemoryCompact(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "scope member", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: unexpected arguments: %v", opts.args)
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	res, raw, err := client.CompactMemory(ctx, swarmID, swarmcore.CompactMemoryRequest{
		Scope:     opts.value("scope"),
		MemberRef: stripAtPrefix(opts.value("member")),
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if !res.Compacted {
		fmt.Fprintf(w, "%s 无需归档 (%d B, %d 行)\n", res.Path, res.Bytes, res.Lines)
		return nil
	}
	fmt.Fprintf(w, "已归档 %d 条记录至 %s，释放 %d B（剩余 %d B, %d 行）\n",
		res.ArchivedEntries, res.ArchivedTo, res.FreedBytes, res.Bytes, res.Lines)
	return nil
}

func runV2MemoryStatus(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: unexpected arguments: %v", opts.args)
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, resolveV2MemberID(opts))
	if err != nil {
		return err
	}
	defer closeFn()

	report, raw, err := client.MemoryStatus(ctx, swarmID)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SCOPE\tPATH\tBYTES\tLINES\tSTATUS")
	for _, sc := range report.Scopes {
		status := "ok"
		if !sc.Exists {
			status = "missing"
		} else if sc.OverHardLimit {
			status = "over_limit"
		} else if sc.Drifted {
			status = "drifted"
		} else if sc.OverSoftLimit {
			status = "warn_80%"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d/%d\t%d/%d\t%s\n",
			sc.ScopeKey, sc.Path, sc.Bytes, sc.MaxBytes, sc.Lines, sc.MaxLines, status)
	}
	return tw.Flush()
}

func runV2CronGroup(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) == 0 {
		return showV2Help(w, []string{"cron"})
	}
	action, rest := args[0], args[1:]
	switch action {
	case "add":
		return runV2CronAdd(ctx, injected, rt, rest, w)
	case "after":
		return runV2CronAfter(ctx, injected, rt, rest, w)
	case "update":
		return runV2CronUpdate(ctx, injected, rt, rest, w)
	case "ls", "list":
		return runV2CronList(ctx, injected, rt, rest, w)
	case "rm", "remove", "delete":
		return runV2CronRemove(ctx, injected, rt, rest, w)
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: unknown cron subcommand %q (expected add|after|update|ls|rm)", action)
	}
}

func runV2CronAdd(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "to member tz timezone name schedule expr prompt delivery", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	pos := opts.args
	if len(pos) == 3 && opts.value("swarm") == "" && swarmcore.ValidateSwarmID(pos[0]) == nil {
		posSwarm, pos = pos[0], pos[1:]
	}
	expr := opts.value("schedule")
	if e := opts.value("expr"); e != "" {
		if expr != "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --expr and --schedule")
		}
		expr = e
	}
	prompt := strings.TrimSpace(opts.rawValue("prompt"))
	switch len(pos) {
	case 2:
		if expr == "" {
			expr = strings.TrimSpace(pos[0])
		}
		if prompt == "" {
			prompt = strings.TrimSpace(pos[1])
		}
	case 1:
		if expr == "" {
			expr = strings.TrimSpace(pos[0])
		} else if prompt == "" {
			prompt = strings.TrimSpace(pos[0])
		}
	case 0:
	default:
		return fmt.Errorf("SWARM_INVALID_INPUT: usage: roami swarm cron add <expr> --to <member> <prompt>")
	}
	if expr == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: cron expression is required")
	}
	if prompt == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: cron prompt is required")
	}
	target := stripAtPrefix(opts.value("to"))
	if m := stripAtPrefix(opts.value("member")); m != "" {
		if target != "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --to and --member")
		}
		target = m
	}
	if target == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: --to (or --member) is required")
	}
	tz := opts.value("tz")
	if t := opts.value("timezone"); t != "" {
		if tz != "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --tz and --timezone")
		}
		tz = t
	}
	delivery := ""
	if opts.has("delivery") {
		rawDelivery := strings.TrimSpace(opts.value("delivery"))
		if rawDelivery == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --delivery must be direct or group")
		}
		mode, modeErr := swarmcore.NormalizeCronDeliveryMode(rawDelivery)
		if modeErr != nil {
			return fmt.Errorf("SWARM_INVALID_INPUT: %v", modeErr)
		}
		delivery = mode
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	job, raw, err := client.CreateCron(ctx, swarmID, V2CreateCronRequest{
		Name:           opts.value("name"),
		TargetMemberID: target,
		Schedule:       expr,
		Timezone:       tz,
		Prompt:         prompt,
		DeliveryMode:   delivery,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已创建定时提醒 %s (%s) → %s: %s\n", job.ID, job.Schedule, job.TargetMemberID, job.Prompt)
	return nil
}

func runV2CronUpdate(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "name member to expr schedule tz timezone delivery prompt", "enable disable")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: cron ID is required")
	}
	cronID := strings.TrimSpace(pos[0])
	if opts.switches["enable"] && opts.switches["disable"] {
		return fmt.Errorf("SWARM_INVALID_INPUT: cannot pass both --enable and --disable")
	}
	if opts.has("member") && opts.has("to") {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --member and --to")
	}
	if opts.has("expr") && opts.has("schedule") {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --expr and --schedule")
	}
	if opts.has("tz") && opts.has("timezone") {
		return fmt.Errorf("SWARM_INVALID_INPUT: do not mix --tz and --timezone")
	}

	var req V2UpdateCronRequest
	changed := false
	if opts.switches["enable"] {
		v := true
		req.Enabled = &v
		changed = true
	} else if opts.switches["disable"] {
		v := false
		req.Enabled = &v
		changed = true
	}
	if opts.has("name") {
		v := opts.value("name")
		req.Name = &v
		changed = true
	}
	if opts.has("expr") {
		v := strings.TrimSpace(opts.value("expr"))
		if v == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --expr cannot be empty")
		}
		req.Schedule = &v
		changed = true
	} else if opts.has("schedule") {
		v := strings.TrimSpace(opts.value("schedule"))
		if v == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --schedule cannot be empty")
		}
		req.Schedule = &v
		changed = true
	}
	if opts.has("tz") {
		v := strings.TrimSpace(opts.value("tz"))
		req.Timezone = &v
		changed = true
	} else if opts.has("timezone") {
		v := strings.TrimSpace(opts.value("timezone"))
		req.Timezone = &v
		changed = true
	}
	if opts.has("delivery") {
		rawDelivery := strings.TrimSpace(opts.value("delivery"))
		if rawDelivery == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --delivery must be direct or group")
		}
		mode, modeErr := swarmcore.NormalizeCronDeliveryMode(rawDelivery)
		if modeErr != nil {
			return fmt.Errorf("SWARM_INVALID_INPUT: %v", modeErr)
		}
		req.DeliveryMode = &mode
		changed = true
	}
	if opts.has("prompt") {
		v := strings.TrimSpace(opts.rawValue("prompt"))
		if v == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --prompt cannot be empty")
		}
		req.Prompt = &v
		changed = true
	}

	rawMember := ""
	if opts.has("member") {
		rawMember = stripAtPrefix(opts.value("member"))
		if rawMember == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --member cannot be empty")
		}
		changed = true
	} else if opts.has("to") {
		rawMember = stripAtPrefix(opts.value("to"))
		if rawMember == "" {
			return fmt.Errorf("SWARM_INVALID_INPUT: --to cannot be empty")
		}
		changed = true
	}
	if !changed {
		return fmt.Errorf("SWARM_INVALID_INPUT: at least one field to update is required")
	}

	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	if rawMember != "" {
		resolvedID, resolveErr := resolveV2CronMemberID(ctx, client, swarmID, rawMember)
		if resolveErr != nil {
			return resolveErr
		}
		req.TargetMemberID = &resolvedID
	}

	job, raw, err := client.UpdateCron(ctx, swarmID, cronID, req)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	state := "enabled"
	if !job.Enabled {
		state = "disabled"
	}
	fmt.Fprintf(w, "已更新定时任务 %s (%s, %s) → %s: %s\n", job.ID, fallbackDash(job.Schedule), state, job.TargetMemberID, job.Prompt)
	return nil
}

func resolveV2CronMemberID(ctx context.Context, client *V2Client, swarmID, ref string) (string, error) {
	snap, _, err := client.GetSwarm(ctx, swarmID)
	if err != nil {
		return "", err
	}
	for _, m := range snap.Members {
		if m.ID == ref {
			return m.ID, nil
		}
	}
	for _, m := range snap.Members {
		if strings.EqualFold(m.Name, ref) {
			return m.ID, nil
		}
	}
	if strings.EqualFold(ref, string(swarmcore.RoleMain)) {
		for _, m := range snap.Members {
			if m.Role == swarmcore.RoleMain {
				return m.ID, nil
			}
		}
	}
	return "", fmt.Errorf("SWARM_INVALID_INPUT: member %q not found in swarm %s", ref, swarmID)
}

func runV2CronAfter(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "to name prompt", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	pos := opts.args
	if len(pos) == 3 && opts.value("swarm") == "" && swarmcore.ValidateSwarmID(pos[0]) == nil {
		posSwarm, pos = pos[0], pos[1:]
	}
	if len(pos) < 1 || len(pos) > 2 {
		return fmt.Errorf("SWARM_INVALID_INPUT: usage: roami swarm cron after <duration> <prompt> [--to <member>]")
	}
	afterSecs, err := parseDurationSeconds(pos[0])
	if err != nil {
		return err
	}
	prompt := strings.TrimSpace(opts.rawValue("prompt"))
	if len(pos) == 2 && prompt == "" {
		prompt = strings.TrimSpace(pos[1])
	}
	if prompt == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: reminder prompt is required")
	}
	memberID := resolveV2MemberID(opts)
	target := stripAtPrefix(opts.value("to"))
	if target == "" {
		target = memberID
	}
	if target == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: --to is required (or set %s)", envMemberID)
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	job, raw, err := client.CreateCron(ctx, swarmID, V2CreateCronRequest{
		Name:           opts.value("name"),
		TargetMemberID: target,
		AfterSeconds:   afterSecs,
		Prompt:         prompt,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已创建延迟提醒 %s (+%ds) → %s: %s\n", job.ID, afterSecs, job.TargetMemberID, job.Prompt)
	return nil
}

func runV2CronList(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	jobs, raw, err := client.ListCrons(ctx, swarmID)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if len(jobs) == 0 {
		fmt.Fprintln(w, "暂无定时任务")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tTARGET\tSPEC\tENABLED\tNEXT_RUN\tPROMPT")
	for _, j := range jobs {
		spec := j.Schedule
		if spec == "" && j.RunAtMS > 0 {
			spec = "once@" + formatV2Time(j.RunAtMS)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%t\t%s\t%s\n",
			j.ID, j.TargetMemberID, fallbackDash(spec), j.Enabled, formatV2Time(j.NextRunMS), j.Prompt)
	}
	return tw.Flush()
}

func runV2CronRemove(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm, pos, err := takeOptionalSwarmPositional(opts, 1)
	if err != nil {
		return err
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: cron ID is required")
	}
	cronID := strings.TrimSpace(pos[0])
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	raw, err := client.DeleteCron(ctx, swarmID, cronID)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已删除定时任务 %s\n", cronID)
	return nil
}

func runV2New(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	if isMemberModeEnv() {
		return fmt.Errorf("%w: 成员模式下禁止创建其他团队", swarmcore.ErrScopeMismatch)
	}
	opts, err := parseV2Options(args, "dir project slug", "")
	if err != nil {
		return err
	}
	if len(opts.args) != 1 || strings.TrimSpace(opts.args[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: swarm name is required")
	}
	name := strings.TrimSpace(opts.args[0])
	projectDir := opts.value("dir")
	if projectDir == "" {
		projectDir, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	if strings.HasPrefix(projectDir, "~/") {
		if home, herr := os.UserHomeDir(); herr == nil {
			projectDir = filepath.Join(home, projectDir[2:])
		}
	}
	projectDir, err = filepath.Abs(projectDir)
	if err != nil {
		return err
	}

	client, closeFn, err := openV2Client(injected, rt, opts, "", "")
	if err != nil {
		return err
	}
	defer closeFn()

	snap, raw, err := client.CreateSwarm(ctx, V2CreateSwarmRequest{
		Name:       name,
		Slug:       opts.value("slug"),
		ProjectID:  opts.value("project"),
		ProjectDir: projectDir,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	fmt.Fprintf(w, "已创建团队 %s (%s, slug=%s) 目录: %s\n", snap.Swarm.Name, snap.Swarm.ID, fallbackDash(snap.Swarm.Slug), snap.Swarm.ProjectDir)
	return nil
}

func runV2List(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "project", "archived")
	if err != nil {
		return err
	}
	if len(opts.args) != 0 {
		return fmt.Errorf("SWARM_INVALID_INPUT: unexpected arguments: %v", opts.args)
	}
	// Member-side cross-swarm isolation: block listing other Swarms when running as a member.
	if isMemberModeEnv() {
		return fmt.Errorf("%w: 成员模式下禁止列出其他团队，请使用 roami swarm status 或 roami swarm whoami 查看当前团队", swarmcore.ErrScopeMismatch)
	}
	client, closeFn, err := openV2Client(injected, rt, opts, "", "")
	if err != nil {
		return err
	}
	defer closeFn()

	swarms, raw, err := client.ListSwarms(ctx, opts.value("project"), opts.switches["archived"])
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	if len(swarms) == 0 {
		fmt.Fprintln(w, "暂无团队")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tSTATE\tONLINE\tDIR")
	for _, s := range swarms {
		state := "active"
		if s.Archived {
			state = "archived"
		} else if s.Paused {
			state = "paused"
		}
		online := "-"
		if s.MemberCount > 0 || s.OnlineCount > 0 {
			online = fmt.Sprintf("%d/%d", s.OnlineCount, s.MemberCount)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", s.ID, s.Name, state, online, s.ProjectDir)
	}
	return tw.Flush()
}

func runV2Status(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	snap, raw, err := client.GetSwarm(ctx, swarmID)
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	state := "active"
	if snap.Swarm.Archived {
		state = "archived"
	} else if snap.Swarm.Paused {
		state = "paused"
	}
	fmt.Fprintf(w, "团队: %s (%s) [%s]\n", snap.Swarm.Name, snap.Swarm.ID, state)
	if snap.Swarm.ProjectDir != "" {
		fmt.Fprintf(w, "目录: %s\n", snap.Swarm.ProjectDir)
	}
	fmt.Fprintf(w, "摘要: 成员 %d | 任务 %d | 产物 %d | 定时 %d\n",
		len(snap.Members), len(snap.Tasks), len(snap.Artifacts), len(snap.Crons))
	if len(snap.Members) > 0 {
		fmt.Fprintln(w, "\n成员:")
		if err := renderV2MembersTable(w, snap.Members); err != nil {
			return err
		}
	}
	if len(snap.Tasks) > 0 {
		fmt.Fprintln(w, "\n任务:")
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATUS\tASSIGNEE\tTITLE")
		for _, t := range snap.Tasks {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", t.ID, t.Status, fallbackDash(t.AssigneeMemberID), t.Title)
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	return nil
}

func runV2PauseResume(ctx context.Context, injected *V2Client, rt runtime.Runtime, args []string, pause bool, w io.Writer) error {
	opts, err := parseV2Options(args, "", "")
	if err != nil {
		return err
	}
	posSwarm := ""
	if len(opts.args) == 1 {
		posSwarm = opts.args[0]
	} else if len(opts.args) > 1 {
		return fmt.Errorf("SWARM_INVALID_INPUT: expected at most 1 argument, got %d", len(opts.args))
	}
	swarmID, err := resolveV2SwarmID(opts, posSwarm)
	if err != nil {
		return err
	}
	memberID := resolveV2MemberID(opts)
	client, closeFn, err := openV2Client(injected, rt, opts, swarmID, memberID)
	if err != nil {
		return err
	}
	defer closeFn()

	var entry swarmcore.SwarmEntry
	var raw json.RawMessage
	if pause {
		entry, raw, err = client.PauseSwarm(ctx, swarmID)
	} else {
		entry, raw, err = client.ResumeSwarm(ctx, swarmID)
	}
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, raw)
	}
	verb := "恢复"
	if pause {
		verb = "暂停"
	}
	fmt.Fprintf(w, "已%s团队 %s (%s)\n", verb, entry.Name, entry.ID)
	return nil
}

func runV2MigrateLegacy(rt runtime.Runtime, args []string, w io.Writer) error {
	if isMemberModeEnv() {
		return fmt.Errorf("%w: 成员模式下禁止执行存量迁移", swarmcore.ErrScopeMismatch)
	}
	opts, err := parseV2Options(args, "db target dir project limit", "")
	if err != nil {
		return err
	}
	if len(opts.args) != 1 || strings.TrimSpace(opts.args[0]) == "" {
		return fmt.Errorf("SWARM_INVALID_INPUT: legacy swarm ID is required")
	}
	legacyID := strings.TrimSpace(opts.args[0])
	paths, err := storage.ResolvePaths(rt.HomeDir, rt.DataDir)
	if err != nil {
		return err
	}
	dbPath := opts.value("db")
	if dbPath == "" {
		dbPath = filepath.Join(paths.Database, "agents", "runtime.db")
	}
	limit := 0
	if opts.has("limit") {
		n, err := strconv.Atoi(opts.value("limit"))
		if err != nil || n < 1 {
			return fmt.Errorf("SWARM_INVALID_INPUT: --limit must be a positive integer")
		}
		limit = n
	}
	projectDir := opts.value("dir")
	if projectDir != "" {
		if strings.HasPrefix(projectDir, "~/") {
			if home, herr := os.UserHomeDir(); herr == nil {
				projectDir = filepath.Join(home, projectDir[2:])
			}
		}
		projectDir, err = filepath.Abs(projectDir)
		if err != nil {
			return err
		}
	}

	store, err := swarmcore.OpenStore(paths)
	if err != nil {
		return err
	}
	defer store.Close()

	result, err := store.MigrateLegacySwarm(swarmcore.LegacyMigrateOptions{
		LegacyDBPath:  dbPath,
		LegacySwarmID: legacyID,
		TargetSwarmID: opts.value("target"),
		ProjectDir:    projectDir,
		ProjectID:     opts.value("project"),
		MessageLimit:  limit,
	})
	if err != nil {
		return err
	}
	if isV2JSON(opts) {
		return writeJSON(w, map[string]any{"data": result})
	}
	status := "已迁入"
	if result.AlreadyExisted {
		status = "已增量同步"
	}
	fmt.Fprintf(w, "%s团队 %s (%s)\n", status, result.Swarm.Name, result.Swarm.ID)
	fmt.Fprintf(w, "成员: 导入 %d / 跳过 %d | 任务: 导入 %d / 跳过 %d | 消息: 导入 %d / 跳过 %d\n",
		result.MembersImported, result.MembersSkipped,
		result.TasksImported, result.TasksSkipped,
		result.MessagesImported, result.MessagesSkipped)
	return nil
}

func renderV2MembersTable(w io.Writer, members []swarmcore.MemberView) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tNAME\tROLE\tSTATE\tEXECUTOR\tMODEL\tUNREAD\tMISSION")
	for _, m := range members {
		state := string(fallbackRuntimeState(m.RuntimeState))
		if m.Retired {
			state = "retired"
		} else if m.Paused {
			state += "/paused"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
			m.ID, m.Name, m.Role, state, m.Executor, fallbackDash(m.Model), m.UnreadCount, compactPreview(m.Mission, 40))
	}
	return tw.Flush()
}

func renderV2MessageLine(w io.Writer, msg swarmcore.Message) {
	author := strings.TrimSpace(msg.AuthorName)
	if author == "" {
		author = string(msg.AuthorKind)
	}
	target := ""
	if msg.RecipientMemberID != "" {
		target = " → " + msg.RecipientMemberID
	}
	ts := formatV2Time(msg.CreatedMS)
	if ts != "-" {
		fmt.Fprintf(w, "#%d [%s] %s%s (%s): %s\n", msg.ID, msg.Kind, author, target, ts, msg.Body)
		return
	}
	fmt.Fprintf(w, "#%d [%s] %s%s: %s\n", msg.ID, msg.Kind, author, target, msg.Body)
}

func fallbackRuntimeState(s swarmcore.RuntimeState) swarmcore.RuntimeState {
	if strings.TrimSpace(string(s)) == "" {
		return swarmcore.StateOffline
	}
	return s
}

func fallbackDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return strings.TrimSpace(s)
}

func compactPreview(s string, maxRunes int) string {
	cleaned := strings.Join(strings.Fields(s), " ")
	if cleaned == "" {
		return "-"
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return cleaned
	}
	return string(runes[:maxRunes-1]) + "…"
}

func formatV2Time(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04:05")
}

var v2HelpSpecs = map[string]helpSpec{
	"whoami":             {"查看自身角色、框架/模型、长久主线与队友", "[--swarm ID] [--as MEMBER] [--json]", "roami swarm whoami", []string{"默认读取 ROAMI_SWARM_ID 与 ROAMI_MEMBER_ID。"}},
	"tasks":              {"查询任务板", "[--mine] [--assignee M] [--status todo,doing] [--json]", "roami swarm tasks --mine --status todo,doing", nil},
	"task add":           {"新建任务", "<TITLE> [--to MEMBER] [--desc TEXT] [--status STATUS] [--json]", `roami swarm task add "补齐单测" --to api`, nil},
	"task update":        {"更新任务状态或指派", "<TASK_ID> [--status todo|doing|done|blocked] [--to MEMBER] [--need-human] [--json]", "roami swarm task update t-1 --status doing", nil},
	"say":                {"群聊发言或向队友发私信", "<TEXT> [--to MEMBER] [--json]", `roami swarm say "已完成，请 @Main 复核"`, []string{"带 --to 发一对一私信，不带 --to 发群聊并自动解析 @ 提及。"}},
	"inbox":              {"拉取收件箱消息", "[--unread] [--no-mark-read] [--json]", "roami swarm inbox --unread", []string{"默认自动推进已读游标；传 --no-mark-read 仅预览。"}},
	"chat":               {"查看最近群聊或私信上下文", "[--limit N] [--after ID | --before ID] [--to MEMBER] [--json]", "roami swarm chat --limit 20", nil},
	"members":            {"列出团队成员及实时状态", "[--all] [--json]", "roami swarm members", nil},
	"submit":             {"登记交付产物文件", "--file <RELPATH> --summary <TEXT> [--task ID] [--kind deliverable|evidence] [--json]", `roami swarm submit --file .roami/teams/promo/deliverables/2026-12-21/report.html --summary "周度复盘" --kind deliverable`, nil},
	"artifacts":          {"列出或管理团队产物清单", "[ls|archive|unarchive|rm] [--task ID] [--kind all|deliverable|evidence] [--archived active|archived|all] [--limit N] [--json]", "roami swarm artifacts ls --kind deliverable --limit 20", nil},
	"cron add":           {"添加周期定时提醒", "<EXPR> --to|--member <MEMBER> <PROMPT> [--delivery direct|group] [--tz TZ] [--name NAME] [--json]", `roami swarm cron add "0 9 * * *" --member Main --delivery direct "每日开班"`, nil},
	"cron after":         {"添加一次性延迟提醒", "<DURATION> <PROMPT> [--to MEMBER] [--name NAME] [--json]", `roami swarm cron after 30m "回头巡检"`, []string{"省略 --to 时默认提醒当前成员。"}},
	"cron update":        {"更新定时提醒", "<CRON_ID> [--name NAME] [--member MEMBER] [--expr EXPR] [--tz TZ] [--delivery direct|group] [--prompt TEXT] [--enable|--disable] [--json]", `roami swarm cron update cr-1 --expr "0 10 * * *" --delivery group --enable`, nil},
	"cron ls":            {"列出团队定时提醒", "[--json]", "roami swarm cron ls", nil},
	"cron rm":            {"删除定时提醒", "<CRON_ID> [--json]", "roami swarm cron rm cr-1", nil},
	"member add":         {"拉新成员入群", "<NAME> --executor <EXEC> [--slug SLUG] [--model M] [--role main|member] [--mission TEXT] [--start|--no-start] [--json]", `roami swarm member add api --slug api --executor codex --model gpt-5.3-codex --mission "后端开发"`, nil},
	"member remove":      {"移除并停用成员", "<MEMBER> [--json]", "roami swarm member remove api", nil},
	"member mission":     {"更新成员长久主线", "<MEMBER> <TEXT> [--json]", `roami swarm member mission api "负责接口质量与发布"`, nil},
	"member switch":      {"热切换成员执行器与模型", "<MEMBER> [--executor EXEC] [--model M] [--mission TEXT] [--no-restart] [--json]", "roami swarm member switch api --executor codex --model gpt-5.3-codex", []string{"默认自动重启新会话并保留全部历史任务与群聊；传 --no-restart 仅保存配置。"}},
	"member start":       {"启动成员会话", "<MEMBER> [--json]", "roami swarm member start api", nil},
	"member restart":     {"新开/重启成员会话", "<MEMBER> [--json]", "roami swarm member restart api", nil},
	"member stop":        {"停止成员会话", "<MEMBER> [--json]", "roami swarm member stop api", nil},
	"member slug-rename": {"受控重命名成员 slug 并迁移目录", "<MEMBER> <NEW_SLUG> [--json]", "roami swarm member slug-rename data metrics", nil},
	"slug rename":        {"受控重命名团队 slug 并迁移目录", "<NEW_SLUG> [--json]", "roami swarm slug rename promo", nil},
	"memory read":        {"读取受管团队记忆或角色手册", "--scope team|member [--member REF] [--json]", "roami swarm memory read --scope team", nil},
	"memory write":       {"受管写入团队记忆或角色手册（支持 CAS 与自动滚动归档）", "--scope team|member [--member REF] (--content TEXT | --file PATH) [--expected-sha256 SHA] [--json]", "roami swarm memory write --scope team --file MEMORY.md", nil},
	"memory append":      {"向受管记忆或角色实操经验沉淀区段追加条目", "--scope team|member [--member REF] [--section HEADING] (<ENTRY> | --entry TEXT) [--json]", `roami swarm memory append --scope member "- [2026-12-21] 有效命令"`, nil},
	"memory compact":     {"手动触发受管记忆按月滚动归档", "--scope team|member [--member REF] [--json]", "roami swarm memory compact --scope team", nil},
	"memory status":      {"检查所有受管记忆的旁路漂移与容量状态", "[SWARM_ID] [--json]", "roami swarm memory status", nil},
	"new":                {"创建新团队", "<NAME> [--slug SLUG] [--dir PATH] [--project ID] [--json]", `roami swarm new "开发小组" --slug dev --dir /path/to/repo`, nil},
	"ls":                 {"列出所有团队（外部人工使用）", "[--project ID] [--archived] [--json]", "roami swarm ls", []string{"成员模式下禁止列出其他团队。"}},
	"status":             {"查看团队实时快照", "[SWARM_ID] [--json]", "roami swarm status", nil},
	"pause":              {"暂停团队后台调度", "[SWARM_ID] [--json]", "roami swarm pause", nil},
	"resume":             {"恢复团队后台调度", "[SWARM_ID] [--json]", "roami swarm resume", nil},
	"migrate-legacy":     {"只读迁移存量团队至独立数据库", "<LEGACY_SWARM_ID> [--db PATH] [--target ID] [--dir PATH] [--project ID] [--limit N] [--json]", "roami swarm migrate-legacy sw-63020cb635af47eeb76d1025a865aa56", []string{"幂等、只读旧库、保留原 member_id 以续接记忆路径。"}},
}

func showV2Help(w io.Writer, topics []string) error {
	name := strings.Join(topics, " ")
	aliases := map[string]string{
		"list":         "ls",
		"create":       "new",
		"show":         "status",
		"member rm":    "member remove",
		"member ls":    "members",
		"member list":  "members",
		"cron list":    "cron ls",
		"cron remove":  "cron rm",
		"cron delete":  "cron rm",
		"task ls":      "tasks",
		"task list":    "tasks",
		"artifact":     "artifacts",
		"artifacts ls": "artifacts",
		"artifact ls":  "artifacts",
	}
	if alias, ok := aliases[name]; ok {
		name = alias
	}
	p := clihelp.Page{
		Command: "roami swarm v2",
		Summary: "Go 原生极简团队协作 CLI（直连 /api/v2/swarms 与本机 swarm-v2.sock）",
		Usage:   []string{"roami swarm [v2] <命令> [参数]"},
		More:    "roami swarm v2 <命令> -h",
	}
	if spec, ok := v2HelpSpecs[name]; ok {
		p.Command = "roami swarm " + name
		p.Summary = spec.summary
		p.Usage = []string{p.Command + " " + spec.syntax}
		p.Examples = []clihelp.Entry{{Name: spec.example}}
		p.Notes = spec.notes
		p.Sections = []clihelp.Section{{
			Title: "通用选项",
			Entries: []clihelp.Entry{
				{Name: "--swarm ID", Description: "指定团队 ID（默认读取 ROAMI_SWARM_ID）"},
				{Name: "--as MEMBER", Description: "指定成员标识（默认读取 ROAMI_MEMBER_ID）"},
				{Name: "--sock PATH", Description: "指定本机 Unix Socket 路径（默认 ROAMI_SWARM_SOCK 或 ~/.roami/run/swarm-v2.sock）"},
				{Name: "--server URL", Description: "指定 Roami Web 服务地址（外部人工模式）"},
				{Name: "--json", Description: "输出 JSON"},
			},
		}}
		p.More = "roami swarm v2 --help"
		return p.Render(w)
	}
	if name != "" && name != "task" && name != "cron" && name != "member" && name != "slug" && name != "memory" {
		return fmt.Errorf("未知团队 v2 帮助主题 %q；使用 roami swarm v2 --help 查看命令", name)
	}
	var rows []clihelp.Entry
	if name != "" {
		prefix := name + " "
		for k, spec := range v2HelpSpecs {
			if sub, ok := strings.CutPrefix(k, prefix); ok {
				rows = append(rows, clihelp.Entry{Name: sub, Description: spec.summary})
			}
		}
		p.Command = "roami swarm " + name
		p.Usage = []string{p.Command + " <子命令> [参数]"}
		p.More = p.Command + " <子命令> -h"
	} else {
		for k, spec := range v2HelpSpecs {
			if !strings.Contains(k, " ") {
				rows = append(rows, clihelp.Entry{Name: k, Description: spec.summary})
			}
		}
		rows = append(rows,
			clihelp.Entry{Name: "task", Description: "新建或更新任务板条目（add / update）"},
			clihelp.Entry{Name: "cron", Description: "管理周期定时提醒与一次性延迟闹钟（add / after / update / ls / rm）"},
			clihelp.Entry{Name: "member", Description: "管理成员、长久主线、热切换框架与会话（add / remove / mission / switch / start / restart / stop / slug-rename）"},
			clihelp.Entry{Name: "slug", Description: "受控重命名团队 slug 并迁移目录（rename）"},
			clihelp.Entry{Name: "memory", Description: "读写与维护宿主受管记忆（read / write / append / compact / status）"},
		)
	}
	slices.SortFunc(rows, func(a, b clihelp.Entry) int { return strings.Compare(a.Name, b.Name) })
	p.Sections = []clihelp.Section{{Title: "命令", Entries: rows}}
	p.Examples = []clihelp.Entry{
		{Name: "roami swarm whoami"},
		{Name: "roami swarm tasks --mine"},
		{Name: `roami swarm say "已完成，请 @Main 复核"`},
		{Name: "roami swarm member switch api --executor codex --model gpt-5.3-codex"},
	}
	p.Notes = []string{
		"存在 ROAMI_SWARM_SOCK 或默认 ~/.roami/run/swarm-v2.sock 时自动免登直连本机 Unix Socket；否则使用 Roami Web HTTPS 客户端。",
		"成员模式（ROAMI_SWARM_ID + ROAMI_MEMBER_ID）下自动屏蔽 ls，防止跨团队发现。",
		"支持执行器：" + strings.Join(swarmcore.SupportedExecutors(), ", ") + "。",
	}
	return p.Render(w)
}
