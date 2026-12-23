package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	agentruntime "github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/cli/agent/daemon"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/embedded"
	"github.com/ybz21/Roami/internal/modelgateway"
	"github.com/ybz21/Roami/internal/storage"
)

type Build struct {
	Version string
	Channel string
}

func (build Build) Run(args []string) int {
	if len(args) > 0 && args[0] == "gateway" {
		return runAgentGateway(args[1:])
	}
	if len(args) > 0 && args[0] == "mcp" {
		return build.runMCP(args[1:])
	}
	if len(args) == 1 && args[0] == "installed-status" {
		if err := build.InstalledStatus(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "install-probe" {
		return build.runInstallProbe(args[1:])
	}
	if len(args) > 0 && (args[0] == "prepare-upgrade" || args[0] == "resume-upgrade") {
		return runAgentUpgrade(args)
	}
	if len(args) > 0 && args[0] == "install-bundle" {
		return build.runBundle(args[1:])
	}
	if len(args) > 0 && args[0] == "capability" {
		return runAgentCapability(args[1:])
	}
	if len(args) > 0 && args[0] == "reminder" {
		return runAgentReminder(args[1:])
	}
	if len(args) > 0 && args[0] == "notification-preferences" {
		return runAgentNotificationPreferences(args[1:])
	}
	if len(args) > 0 && args[0] == "control" {
		return runAgentControl(args[1:])
	}
	if len(args) > 0 && args[0] == "execution" {
		return runAgentExecution(args[1:])
	}
	if len(args) > 0 && args[0] == "trace" {
		return runAgentTrace(args[1:])
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_ = clihelp.GroupPage("agent").Render(os.Stdout)
		return 0
	}
	sub := args[0]
	fs := clihelp.NewCommandFlags("agent " + sub)
	runtimeDir := fs.String("runtime-dir", "", "Python runtime project")
	venvDir := fs.String("venv-dir", "", "Writable Python virtual environment directory")
	project := fs.String("project", "", "bound project for an external Main wakeup")
	conversation := fs.String("conversation", "", "conversation ID")
	text := fs.String("text", "", "message text")
	file := fs.String("file", "", "message/result file, or - for stdin")
	key := fs.String("key", "", "idempotency key")
	task := fs.String("task", "", "task ID")
	dispatch := fs.String("dispatch", "", "session assignment ID supplied with the task")
	run := fs.String("run", "", "run ID")
	operation := fs.String("operation", "", "steering operation ID")
	revision := fs.Int("revision", 1, "task revision")
	source := fs.String("source", "local-cli", "proactive source")
	title := fs.String("title", "New conversation", "conversation title")
	limit := fs.Int("limit", 20, "history page size (1-100)")
	before := fs.String("before", "", "history olderCursor from the previous page")
	branch := fs.String("branch", "", "history branch ID")
	_ = fs.Bool("json", true, "JSON output")
	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected positional arguments")
		return 2
	}
	fail := func(err error) int { fmt.Fprintln(os.Stderr, err); return 1 }
	if sub == "setup" || sub == "init" || sub == "serve" {
		dir, err := agentRuntimeDir(*runtimeDir)
		if err != nil {
			return fail(err)
		}
		if *venvDir != "" {
			absVenv, absErr := filepath.Abs(*venvDir)
			if absErr != nil {
				return fail(absErr)
			}
			_ = os.Setenv("ROAMI_AGENT_VENV", absVenv)
		}
		if sub == "setup" {
			if _, e := os.Stat(filepath.Join(dir, "requirements.txt")); e == nil {
				if e = setupBundledAgent(dir, *venvDir); e != nil {
					return fail(e)
				}
				return 0
			}
			cmd := exec.Command("uv", "sync", "--frozen", "--project", dir)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err = cmd.Run(); err != nil {
				return fail(err)
			}
			return 0
		}
		if err = build.initialize(dir); err != nil {
			return fail(err)
		}
		if sub == "init" {
			fmt.Println(`{"ok":true}`)
			return 0
		}
		p, err := agentruntime.Resolve("", "")
		if err != nil {
			return fail(err)
		}
		if err = build.runPython(dir, p, false); err != nil {
			return fail(err)
		}
		return 0
	}
	if sub != "status" && sub != "conversations" && sub != "new" && sub != "send" && sub != "history" && sub != "identity" && sub != "preflight" && sub != "wake" && sub != "report" && sub != "reply" && sub != "notify" && sub != "steer" && sub != "steering" {
		fmt.Fprintf(os.Stderr, "unknown agent command %q\n", sub)
		return 2
	}
	if daemon.HasToolContext() {
		switch sub {
		case "new", "send", "notify", "steer", "preflight":
			return fail(fmt.Errorf("USE_REGISTERED_CLI_CAPABILITY"))
		}
	}
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		return fail(err)
	}
	var body any
	method, path := "GET", "/v1/status"
	switch sub {
	case "conversations":
		path = "/v1/conversations"
	case "new":
		request := map[string]string{"title": *title}
		if *key != "" {
			request["requestKey"] = *key
		}
		method, path, body = "POST", "/v1/conversations", request
	case "preflight":
		if *conversation == "" {
			return fail(fmt.Errorf("--conversation is required"))
		}
		method, path = "POST", "/v1/conversations/"+url.PathEscape(*conversation)+"/preflight"
	case "identity":
		if *conversation == "" {
			return fail(fmt.Errorf("--conversation is required"))
		}
		path = "/v1/conversations/" + url.PathEscape(*conversation) + "/identity"
	case "history":
		if *conversation == "" {
			return fail(fmt.Errorf("--conversation is required"))
		}
		path, err = agentHistoryPath(*conversation, *limit, *before, *branch)
		if err != nil {
			return fail(err)
		}
	case "wake":
		if daemon.HasToolContext() {
			return fail(fmt.Errorf("EXTERNAL_TRIGGER_REQUIRED"))
		}
		if *conversation == "" || *project == "" || *key == "" {
			return fail(fmt.Errorf("wake requires --conversation, --project and --key"))
		}
		content, inputErr := agentInput(*file, *text)
		if inputErr != nil {
			return fail(inputErr)
		}
		method, path = "POST", "/v1/conversations/"+url.PathEscape(*conversation)+"/wake"
		body = map[string]string{"projectId": *project, "requestKey": *key, "text": string(content)}
	case "send", "notify":
		if *conversation == "" {
			return fail(fmt.Errorf("--conversation is required"))
		}
		content, err := agentInput(*file, *text)
		if err != nil {
			return fail(err)
		}
		if *key == "" {
			if sub == "notify" {
				return fail(fmt.Errorf("notify requires --key for durable deduplication"))
			}
			*key = fmt.Sprintf("cli-%d", time.Now().UnixNano())
		}
		method = "POST"
		if sub == "send" {
			path = "/v1/conversations/" + url.PathEscape(*conversation) + "/messages"
			body = map[string]string{"requestKey": *key, "text": string(content)}
		} else {
			path = "/internal/notify"
			body = map[string]string{"conversationId": *conversation, "text": string(content), "source": *source, "dedupeKey": *key}
		}
	case "steer":
		if *task == "" || *key == "" || *revision < 1 {
			return fail(fmt.Errorf("steer requires --task, --revision and --key"))
		}
		revisionSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "revision" {
				revisionSet = true
			}
		})
		if !revisionSet {
			return fail(fmt.Errorf("steer requires explicit --revision"))
		}
		content, err := agentInput(*file, *text)
		if err != nil {
			return fail(err)
		}
		method, path, body = "POST", "/v1/tasks/"+url.PathEscape(*task)+"/steer", map[string]any{"requestKey": *key, "revision": *revision, "text": string(content)}
	case "steering":
		if *task == "" || *operation == "" {
			return fail(fmt.Errorf("steering requires --task and --operation"))
		}
		path = "/v1/tasks/" + url.PathEscape(*task) + "/steering/" + url.PathEscape(*operation)
	case "report":
		if *task == "" || *run == "" || *file == "" {
			return fail(fmt.Errorf("report requires --task, --run and --file"))
		}
		content, err := agentInput(*file, "")
		if err != nil {
			return fail(err)
		}
		var result map[string]any
		if err = json.Unmarshal(content, &result); err != nil {
			return fail(err)
		}
		method, path, body = "POST", "/internal/report", map[string]any{"taskId": *task, "runId": *run, "revision": *revision, "result": result}
	case "reply":
		if *dispatch == "" || *file == "" || *conversation != "" || *text != "" || *task != "" || *run != "" || *key != "" {
			return fail(fmt.Errorf("reply requires --dispatch and --file; routing and idempotency come from the assignment and result JSON"))
		}
		content, err := agentInput(*file, "")
		if err != nil {
			return fail(err)
		}
		var result map[string]any
		if err = json.Unmarshal(content, &result); err != nil {
			return fail(err)
		}
		method, path, body = "POST", "/internal/session-dispatches/"+url.PathEscape(*dispatch)+"/reply", result
	}
	raw, err := daemon.Request(paths.Socket, method, path, body)
	if len(raw) > 0 {
		fmt.Println(string(raw))
	}
	if err != nil {
		return fail(err)
	}
	return 0
}

func agentRuntimeDir(explicit string) (string, error) {
	if explicit == "" {
		explicit = os.Getenv("ROAMI_AGENT_RUNTIME")
	}
	if explicit != "" {
		p, e := filepath.Abs(explicit)
		if e != nil {
			return "", e
		}
		if _, e = os.Stat(filepath.Join(p, "pyproject.toml")); e != nil {
			return "", e
		}
		return p, nil
	}
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	for _, dir := range []string{
		filepath.Join(filepath.Dir(exe), "..", "runtime"),
		filepath.Join(filepath.Dir(exe), "..", "Resources", "bundle", "runtime"),
		filepath.Join(filepath.Dir(exe), "agent-runtime"),
		"agent-runtime",
	} {
		if _, e := os.Stat(filepath.Join(dir, "pyproject.toml")); e == nil {
			return filepath.Abs(dir)
		}
	}
	if embeddedDir := embedded.EnsureAgentRuntime(instance.DataDir()); embeddedDir != "" {
		if _, e := os.Stat(filepath.Join(embeddedDir, "pyproject.toml")); e == nil {
			return filepath.Abs(embeddedDir)
		}
	}
	return "", fmt.Errorf("AGENT_RUNTIME_NOT_INSTALLED: pass --runtime-dir or set ROAMI_AGENT_RUNTIME")
}

func (build Build) initialize(dir string) error {
	return build.initializeContext(context.Background(), dir)
}

func (build Build) initializeContext(ctx context.Context, dir string) error {
	p, err := storage.ResolvePaths("", "")
	if err != nil {
		return err
	}
	if _, err = storage.Open(p.Home, storage.Options{HomeDir: p.Home, DataDir: p.Data}); err != nil {
		return err
	}
	paths, err := agentruntime.Resolve("", "")
	if err != nil {
		return err
	}
	release, err := p.Lock("storage", false)
	if err != nil {
		return err
	}
	defer release()
	catalog, err := p.Catalog()
	if err != nil {
		return err
	}
	ready := false
	for _, entry := range catalog.Databases {
		if entry.ID == "agent-runtime" {
			ready = entry.State == "ready"
			break
		}
	}
	if !ready {
		if err = p.Register(paths.Descriptor("pending")); err != nil {
			return err
		}
	}
	if err = build.runPythonContext(ctx, dir, paths, true); err != nil {
		return err
	}
	return p.Register(paths.Descriptor("ready"))
}

func (build Build) pythonCommand(dir string, p agentruntime.Paths, initialize bool) (*exec.Cmd, error) {
	return build.pythonCommandContext(context.Background(), dir, p, initialize)
}

func (build Build) pythonCommandContext(ctx context.Context, dir string, p agentruntime.Paths, initialize bool) (*exec.Cmd, error) {
	python := os.Getenv("ROAMI_AGENT_PYTHON")
	var venvDir string
	if python == "" {
		var err error
		venvDir, err = resolveVenvDir(dir, "")
		if err != nil {
			return nil, err
		}
		python = venvPythonPath(venvDir)
	}
	if venvDir != "" {
		if _, reqErr := os.Stat(filepath.Join(dir, "requirements.txt")); reqErr == nil {
			_, lookErr := exec.LookPath(python)
			// Never wipe an explicitly configured custom venv that already has a python binary.
			needsSetup := lookErr != nil || (os.Getenv("ROAMI_AGENT_VENV") == "" && !venvIsReady(dir, venvDir))
			if needsSetup {
				if setupErr := setupBundledAgentContext(ctx, dir, venvDir); setupErr != nil {
					return nil, setupErr
				}
			}
		}
	}
	if _, err := exec.LookPath(python); err != nil {
		return nil, fmt.Errorf("AGENT_DEPENDENCIES_MISSING: run roami agent setup --runtime-dir %q", dir)
	}
	args := agentRuntimeArgs(p, initialize, build.Channel)
	var cmd *exec.Cmd
	if initialize {
		cmd = exec.CommandContext(ctx, python, args...)
	} else {
		// Long-running daemon shutdown is managed gracefully by supervisor (pipe EOF -> SIGTERM -> SIGKILL).
		cmd = exec.Command(python, args...)
	}
	cmd.Env = agentEnvironment()
	if !initialize {
		cmd.Env = append(cmd.Env, "ROAMI_MODEL_GATEWAY_SOCKET="+modelgateway.Socket(p.Socket))
	}
	if binary, err := os.Executable(); err == nil {
		cmd.Env = append(cmd.Env, "ROAMI_AGENT_CLI="+binary, "ROAMI_AGENT_VERSION="+build.Version)
	}
	cmd.Dir = dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd, nil
}

func (build Build) runPython(dir string, p agentruntime.Paths, initialize bool) error {
	return build.runPythonContext(context.Background(), dir, p, initialize)
}

func (build Build) runPythonContext(ctx context.Context, dir string, p agentruntime.Paths, initialize bool) error {
	cmd, err := build.pythonCommandContext(ctx, dir, p, initialize)
	if err != nil {
		return err
	}
	if !initialize {
		stop, err := modelgateway.Start(p.Storage, modelgateway.Socket(p.Socket))
		if err != nil {
			return err
		}
		defer stop()
		// Foreground serve has the same parent ownership as the web supervisor.
		closePipe, afterStart, err := attachParentLifetime(cmd)
		if err != nil {
			return err
		}
		defer closePipe()
		if err := cmd.Start(); err != nil {
			closeChildReaderOnStartFailure(cmd)
			return err
		}
		releaseJob := afterStart(cmd.Process)
		defer releaseJob()
		return cmd.Wait()
	}
	return cmd.Run()
}

func agentInput(file, text string) ([]byte, error) {
	var reader io.Reader
	if file == "-" {
		reader = os.Stdin
	} else if file != "" {
		f, e := os.Open(file)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		reader = f
	} else {
		reader = bytes.NewBufferString(text)
	}
	b, e := io.ReadAll(io.LimitReader(reader, 100001))
	if e != nil {
		return nil, e
	}
	if len(b) > 100000 {
		return nil, fmt.Errorf("AGENT_INPUT_TOO_LARGE")
	}
	return b, nil
}

func agentRuntimeArgs(p agentruntime.Paths, initialize bool, channel string) []string {
	_ = channel
	args := []string{
		"-m", "roami_agent.app", "--application", "roami_okr.runtime",
		"--data-root", p.Storage.Data, "--database", p.Database, "--config", p.Config,
	}
	if initialize {
		args = append(args, "--initialize")
	} else {
		args = append(args, "--socket", p.Socket)
	}
	return args
}
