package agent

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	agentexecution "github.com/ybz21/Roami/internal/agent/execution"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/agent/mcode"
	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/instance"
	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/server/config"
	sessiondriver "github.com/ybz21/Roami/internal/session/driver"
	apidriver "github.com/ybz21/Roami/internal/session/driver/api"
	termdriver "github.com/ybz21/Roami/internal/session/driver/term"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

func agentExecutionService(executable string) (agentexecution.Service, func()) {
	rt := runtime.New()
	host := sessionipc.NewManager(rt.DataDir, sessionipc.ResolveTerminalBinary(executable), config.ResolvePath(), memguard.EnvMax, memguard.EnvHigh, memguard.EnvSwap)
	return agentexecution.Service{Runtime: rt, Executable: executable, Terminal: host}, host.Close
}

func agentSessionDrivers(service agentexecution.Service) (*sessiondriver.Registry, *termdriver.Driver) {
	td := termdriver.New(service)
	ad := apidriver.New(apidriver.Options{
		HomeDir:   service.Runtime.HomeDir,
		DataDir:   service.Runtime.DataDir,
		Workspace: service.NativeWorkspacePort(),
	})
	registry := sessiondriver.NewRegistry()
	registry.MustRegister(td)
	registry.MustRegister(ad)
	return registry, td
}

func runAgentExecution(args []string) int {
	if len(args) == 1 && args[0] == "check-peer" {
		return checkExecutionPeer(os.Stdin)
	}
	if len(args) > 0 && args[0] == "context" {
		flags := clihelp.NewCommandFlags("agent execution context")
		flags.Bool("json", false, "return the read-only native execution observation")
		if err := flags.Parse(args[1:]); err != nil {
			if err == flag.ErrHelp {
				return 0
			}
			return 2
		}
		if flags.NArg() != 0 {
			fmt.Fprintln(os.Stderr, "execution context accepts no identity arguments")
			return 2
		}
		exe, _ := os.Executable()
		service, closeHost := agentExecutionService(exe)
		defer closeHost()
		value, err := service.CurrentNativeContext(agentexecution.CurrentPane(), os.Getppid())
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(value)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if len(args) > 0 && args[0] == "catalog" {
		flags := clihelp.NewCommandFlags("agent execution catalog")
		commands := flags.String("commands", "", "comma-separated executable names to observe without running")
		flags.Bool("json", false, "output executor catalog as JSON")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
			if err == flag.ErrHelp {
				return 0
			}
			return 2
		}
		registry, _ := agentSessionDrivers(agentexecution.Service{})
		catalog := agentexecution.DiscoverExecutorsFromRegistry(registry)
		if *commands != "" {
			if err := catalog.ProbeCommands(strings.Split(*commands, ",")); err != nil {
				fmt.Fprintln(os.Stderr, err)
				return 2
			}
		}
		if err := json.NewEncoder(os.Stdout).Encode(catalog); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_ = clihelp.GroupPage("agent execution").Render(os.Stdout)
		return 0
	}
	sub := args[0]
	if sub != "prepared" && sub != "recovery-status" && sub != "select-model" && sub != "observe-model" && sub != "capability-input" && sub != "send-message" && sub != "launch" && sub != "status" && sub != "cancel" && sub != "close" && sub != "cleanup" && sub != "run" && sub != "hold" && sub != "event" && sub != "hook-config" && sub != "notify" && sub != "reconcile-native" && sub != "reconcile-session" {
		fmt.Fprintln(os.Stderr, "unknown execution command")
		return 2
	}
	fs := clihelp.NewCommandFlags("agent execution " + sub)
	file := fs.String("file", "", "execution spec, or - for stdin")
	key := fs.String("key", "", "stable launch key")
	executor := fs.String("executor", "", "lifecycle callback provider")
	chain := fs.String("chain", "", "private original notifier argv")
	if sub == "notify" {
		// Persisted callbacks may still pass this argument.
		fs.String("tmux-bin", "", "retired callback option")
	}
	notification := fs.String("notification", "", "provider completion JSON argument")
	var capability, request string
	var contextTail, requireFreeWorkspace bool
	if sub == "status" {
		fs.BoolVar(&contextTail, "context-tail", false, "include a bounded tail of a stopped provider transcript")
	}
	if sub == "prepared" {
		fs.BoolVar(&requireFreeWorkspace, "require-free-workspace", false, "check the original workspace writer fence")
	}
	if sub == "capability-input" {
		fs.StringVar(&capability, "capability", "", "registered capability name")
		fs.StringVar(&request, "request", "", "signed capability request ID")
	}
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
	var forwardError error
	if sub == "notify" {
		if *file != "" || *chain == "" || *notification == "" || *executor != "codex" {
			return fail(fmt.Errorf("notify requires --executor codex, --chain and --notification"))
		}
		forwardError = agentlifecycle.ForwardNotification(context.Background(), runtime.New().DataDir, *chain, *notification, os.Stdout, os.Stderr)
	}
	release, err := instance.Lease()
	if err != nil {
		return fail(err)
	}
	defer release()
	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	service, closeHost := agentExecutionService(exe)
	defer closeHost()
	registry, termDriver := agentSessionDrivers(service)
	var status agentexecution.Status
	switch sub {
	case "capability-input":
		if *key == "" || capability == "" || request == "" || *file != "" {
			return fail(fmt.Errorf("capability-input requires --key, --capability and --request"))
		}
		proof, err := service.ClaudeCapabilityInput(*key, capability, request)
		if err == nil {
			err = json.NewEncoder(os.Stdout).Encode(proof)
		}
		if err != nil {
			return fail(err)
		}
		return 0
	case "send-message":
		if *file == "" {
			return fail(fmt.Errorf("--file is required"))
		}
		content, e := agentInput(*file, "")
		if e != nil {
			return fail(e)
		}
		var spec agentexecution.MessageSpec
		if e = json.Unmarshal(content, &spec); e != nil {
			return fail(e)
		}
		receipt, e := termDriver.SendMessage(spec)
		if e != nil {
			return fail(e)
		}
		if e = json.NewEncoder(os.Stdout).Encode(receipt); e != nil {
			return fail(e)
		}
		return 0
	case "hook-config":
		config, err := agentexecution.HookConfiguration(exe, *executor)
		if err != nil {
			return fail(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(config); err != nil {
			return fail(err)
		}
		return 0
	case "event", "notify":
		if (*file == "") == (*notification == "") {
			return fail(fmt.Errorf("event requires either --file or --notification"))
		}
		event, err := sessionEventInput(*file, *notification)
		if err != nil {
			return fail(err)
		}
		pane := agentexecution.CurrentPane()
		if *executor == "mcode" {
			session, observedPane := mcode.HookPane(os.Getppid(), os.Getenv(mcode.DataDirEnv))
			if session == "" || observedPane == "" {
				// Global hooks also fire for standalone mcode / mcode exec invocations outside Roami.
				return 0
			}
			_ = os.Setenv("ROAMI_SESSION", session)
			pane = observedPane
		}
		if err = service.ObserveSessionEvent(context.Background(), *executor, pane, event); err != nil {
			if err.Error() == "SESSION_TASK_CANCEL_REQUESTED" {
				if *executor == "mcode" {
					_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"decision": "block", "reason": "The Roami task was cancelled."})
					return 0
				}
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": "The Roami task was cancelled; finish without starting another tool."}})
				return 0
			}
			return fail(err)
		}
		if forwardError != nil {
			return fail(forwardError)
		}
		// Hooks consume this output; never inject receipt JSON as developer context.
		fmt.Println("{}")
		return 0
	case "reconcile-session":
		if *key == "" || *file != "" {
			return fail(fmt.Errorf("reconcile-session requires --key only"))
		}
		result, err := termDriver.Reconcile(context.Background(), *key)
		if err != nil {
			return fail(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return fail(err)
		}
		return 0
	case "reconcile-native":
		if *file == "" || *key == "" {
			return fail(fmt.Errorf("reconcile-native requires --key and --file"))
		}
		content, err := agentInput(*file, "")
		if err != nil {
			return fail(err)
		}
		var proof agentexecution.NativeStopConfirmation
		if err = json.Unmarshal(content, &proof); err != nil {
			return fail(err)
		}
		apiDriver, err := registry.ResolveAPI(apidriver.KindNative)
		if err != nil {
			return fail(err)
		}
		result, err := apiDriver.Reconcile(context.Background(), *key, proof)
		if err != nil {
			return fail(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return fail(err)
		}
		return 0
	case "hold":
		if *file != "-" {
			return fail(fmt.Errorf("hold requires --file - and newline-delimited JSON"))
		}
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 200000))
		var spec agentexecution.Spec
		if err = decoder.Decode(&spec); err != nil {
			return fail(err)
		}
		apiDriver, err := registry.ResolveAPI(spec.Executor)
		if err != nil {
			return fail(fmt.Errorf("INVALID_NATIVE_WORKSPACE_SPEC"))
		}
		runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		if err = apiDriver.Hold(runCtx, agentexecution.ToNativeHoldSpec(spec), decoder, os.Stdout); err != nil {
			return fail(err)
		}
		return 0
	case "launch":
		if *file == "" {
			return fail(fmt.Errorf("--file is required"))
		}
		content, err := executionSpecInput(*file)
		if err != nil {
			return fail(err)
		}
		var spec agentexecution.Spec
		if err = json.Unmarshal(content, &spec); err != nil {
			return fail(err)
		}
		if mode, modeErr := registry.ModeForExecutor(spec.Executor); modeErr == nil && mode == sessiondriver.ModeAPI {
			return fail(fmt.Errorf("INVALID_EXECUTOR"))
		}
		status, err = termDriver.Launch(context.Background(), spec)
		if err != nil {
			return fail(err)
		}
	case "select-model", "observe-model":
		if *file == "" || *key != "" {
			return fail(fmt.Errorf("%s requires --file only", sub))
		}
		content, err := agentInput(*file, "")
		if err != nil {
			return fail(err)
		}
		var spec agentexecution.ModelSelectionSpec
		if err = json.Unmarshal(content, &spec); err != nil {
			return fail(err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		selectModel := service.SelectClaudeModel
		if sub == "observe-model" {
			selectModel = service.ObserveClaudeModel
		}
		result, err := selectModel(ctx, spec)
		if err != nil {
			return fail(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return fail(err)
		}
		return 0
	case "recovery-status":
		result, err := termDriver.ObserveRecovery(context.Background(), *key)
		if err != nil {
			return fail(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return fail(err)
		}
		return 0
	case "prepared":
		result, err := service.PreparedSession(*key)
		if err != nil {
			return fail(err)
		}
		if requireFreeWorkspace {
			if err = service.CheckPreparedWorkspace(context.Background(), result); err != nil {
				return fail(err)
			}
		}
		if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return fail(err)
		}
		return 0
	case "status":
		status, err = termDriver.Status(*key)
		if err == nil && contextTail {
			tail, problem := service.StoppedTranscriptTail(*key, status)
			err = problem
			if err == nil {
				status.ContextTail = &tail
			}
		}
	case "cancel":
		status, err = termDriver.Cancel(*key)
	case "close":
		status, err = termDriver.Close(context.Background(), *key)
	case "cleanup":
		result, err := service.CleanupWorkspace(context.Background(), *key)
		if err != nil {
			return fail(err)
		}
		if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return fail(err)
		}
		return 0
	case "run":
		runCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
		defer stop()
		returnCode := service.Run(runCtx, *key, os.Stdout, os.Stderr)
		if returnCode != nil {
			return fail(returnCode)
		}
		return 0
	}
	if err != nil {
		return fail(err)
	}
	if err = json.NewEncoder(os.Stdout).Encode(status); err != nil {
		return fail(err)
	}
	return 0
}

func checkExecutionPeer(input io.Reader) int {
	var peer struct {
		PID       int    `json:"pid"`
		Pane      string `json:"pane"`
		LaunchKey string `json:"launchKey"`
	}
	if err := json.NewDecoder(io.LimitReader(input, 4096)).Decode(&peer); err != nil || peer.PID < 2 || peer.Pane == "" || peer.LaunchKey == "" {
		return 2
	}
	exe, _ := os.Executable()
	service, closeHost := agentExecutionService(exe)
	defer closeHost()
	if err := service.CheckExecutionPeer(peer.Pane, peer.PID, peer.LaunchKey); err != nil {
		return 1
	}
	return 0
}

func sessionEventInput(file, notification string) (agentexecution.SessionEvent, error) {
	if file == "-" {
		return agentexecution.ReadSessionEvent(os.Stdin)
	}
	if file == "" {
		return agentexecution.ReadSessionEvent(strings.NewReader(notification))
	}
	input, err := os.Open(file)
	if err != nil {
		return agentexecution.SessionEvent{}, err
	}
	defer input.Close()
	return agentexecution.ReadSessionEvent(input)
}
