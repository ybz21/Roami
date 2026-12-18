package swarm

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/terminal/ui"
)

func Run(rt runtime.Runtime, args []string, w io.Writer) error {
	return runWithRoute(rt, args, w, shouldRouteV2(rt, args))
}

func runWithRoute(rt runtime.Runtime, args []string, w io.Writer, routeV2 bool) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return runCommandWithRoute(ctx, rt, args, w, os.Stdin, routeV2)
}

func runCommand(ctx context.Context, rt runtime.Runtime, args []string, w io.Writer, input io.Reader) error {
	return runCommandWithRoute(ctx, rt, args, w, input, shouldRouteV2(rt, args))
}

func runCommandWithRoute(ctx context.Context, rt runtime.Runtime, args []string, w io.Writer, input io.Reader, routeV2 bool) error {
	if routeV2 {
		return runV2Command(ctx, rt, args, w)
	}
	if len(args) > 1 && args[len(args)-1] == "help" && NativeHelpTopic(args[:len(args)-1]) {
		return showHelp(w, args[:len(args)-1])
	}
	command := "ls"
	if len(args) > 0 {
		if !strings.HasPrefix(args[0], "--") || args[0] == "--help" {
			command, args = args[0], args[1:]
		}
	}
	if command == "help" {
		return showHelp(w, args)
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--help" || arg == "-h" {
			topic := []string{command}
			if (command == "member" || command == "schedule") && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
				topic = append(topic, args[0])
			}
			return showHelp(w, topic)
		}
	}
	if command == "--help" || command == "-h" {
		return showHelp(w, nil)
	}
	if command == "schedule" {
		return runSchedule(ctx, rt, args, w)
	}
	if command == "member" {
		if len(args) == 0 {
			return showHelp(w, []string{"member"})
		}
		action := args[0]
		args = args[1:]
		switch action {
		case "ls", "list":
			command = "members"
		case "show":
			command = "work"
		case "add":
			command = "member-add"
		case "register", "lifecycle", "rollover":
			command = "member-" + action
		case "inspect":
			command = "member-inspect"
		default:
			return fmt.Errorf("unknown member command: %s", action)
		}
	}
	valueFlags, switchFlags := "", ""
	switch command {
	case "new", "create":
		valueFlags = "key goal main-conversation dir"
	case "ls", "list":
		switchFlags = "archived"
	case "status", "show", "board":
		switchFlags = "follow"
	case "members", "work", "collect", "recover", "pulse":
	case "chat", "feed":
		valueFlags = "after before limit"
		switchFlags = "follow"
	case "inbox":
		valueFlags = "member before limit task run task-revision"
	case "wake":
		valueFlags = "delegation key context"
		switchFlags = "dry-run"
	case "plan", "control", "migrate", "member-lifecycle", "member-rollover":
		valueFlags = "file"
	case "member-register":
		valueFlags = "file key revision executor duty"
	case "member-inspect":
		valueFlags = "before limit"
	case "member-add":
		valueFlags = "file key revision executor title goal acceptance depends-on member-id"
		switchFlags = "integration"
	case "dependencies":
		valueFlags = "file key revision depends-on"
		switchFlags = "clear"
	case "say":
		valueFlags = "file key to task-revision kind message-key reply-to recipient-member"
	case "post":
		valueFlags = "file key task run task-revision kind message-key reply-to recipient-member to"
	case "pause", "resume", "stop", "archive":
		valueFlags = "key revision"
	default:
		return fmt.Errorf("MANAGED_SWARM_USES_MAIN: unsupported command %q; use roami swarm help", command)
	}
	options, err := parseOptions(args, valueFlags, switchFlags)
	if err != nil {
		return err
	}
	jsonOutput := options.switches["json"] || ui.AgentMode()
	if command == "new" || command == "create" {
		return createSwarm(ctx, options, w, jsonOutput)
	}
	if command == "ls" || command == "list" {
		if err = options.arguments(0, 0); err != nil {
			return err
		}
		client, err := newRuntimeClient(rt)
		if err != nil {
			return err
		}
		defer client.close()
		raw, err := client.request(ctx, "GET", "/v1/swarms", nil)
		if err != nil {
			return err
		}
		if jsonOutput {
			return writeJSON(w, raw)
		}
		var values []snapshot
		if err = responseData(raw, &values); err != nil {
			return err
		}
		return renderDirectory(w, values, options.switches["archived"])
	}
	min, max := 1, 1
	isChat := command == "chat" || command == "feed"
	allowAutoMember := false
	switch command {
	case "chat", "feed", "inbox":
		if len(options.args) == 0 {
			if id := os.Getenv("ROAMI_SWARM_ID"); id != "" {
				options.args = []string{id}
			} else if command == "inbox" && os.Getenv("ROAMI_PANE") != "" {
				min, max = 0, 1
				allowAutoMember = true
			}
		}
	case "member-add", "member-register":
		if options.value("file") == "" {
			min, max = 2, 2
		}
	case "dependencies":
		if options.value("file") == "" {
			min, max = 2, 2
		}
	case "say":
		if options.value("file") == "" {
			if len(options.args) == 1 && !managedID.MatchString(options.args[0]) {
				if id := os.Getenv("ROAMI_SWARM_ID"); id != "" {
					options.args = []string{id, options.args[0]}
					min, max = 2, 2
				} else if os.Getenv("ROAMI_PANE") != "" {
					min, max = 1, 2
					allowAutoMember = true
				} else {
					min, max = 2, 2
				}
			} else {
				min, max = 2, 2
			}
		}
	case "post":
		if options.value("file") == "" {
			min, max = 2, 2
		}
	case "work", "member-inspect", "member-rollover":
		min, max = 2, 2
	}
	if err = options.arguments(min, max); err != nil {
		return err
	}
	path := ""
	if !allowAutoMember {
		path, err = swarmPath(options.args[0])
		if err != nil {
			return err
		}
	}
	if command == "wake" {
		return wakeGoal(ctx, rt, path, options, w, jsonOutput)
	}
	if command == "recover" {
		return recoverTeam(ctx, path, w, jsonOutput)
	}
	if isMutation(command) {
		return mutateSwarm(ctx, rt, command, path, options, w, input, jsonOutput)
	}
	if isChat {
		query, err := chatQuery(options)
		if err != nil {
			return err
		}
		client, err := newRuntimeClient(rt)
		if err != nil {
			return err
		}
		defer client.close()
		return runChat(ctx, client, path, query, options.switches["follow"], w, jsonOutput)
	}
	client, err := newRuntimeClient(rt)
	if err != nil {
		return err
	}
	defer client.close()
	if command == "inbox" {
		return readInbox(ctx, client, path, options, w, jsonOutput)
	}
	if command == "member-inspect" {
		return inspectMember(ctx, client, path, options, w, jsonOutput)
	}
	if command == "pulse" {
		return readPulse(ctx, client, path, w, jsonOutput)
	}
	value, raw, err := readSnapshot(ctx, client, path)
	if err != nil {
		return err
	}
	if command == "work" {
		return showWork(ctx, client, value, options.args[1], w, jsonOutput)
	}
	if options.switches["follow"] {
		return followView(ctx, client, path, value, command, w, jsonOutput)
	}
	if jsonOutput && command == "members" {
		if value.MemberProtocol == 1 && value.Members != nil {
			return writeJSON(w, map[string]any{"data": value.Members})
		}
		work := value.Work
		if len(value.RetiredMembers) > 0 {
			retired := make(map[string]bool, len(value.RetiredMembers))
			for _, member := range value.RetiredMembers {
				retired[member.WorkID] = true
			}
			work = make([]workItem, 0, len(value.Work))
			for _, item := range value.Work {
				if !retired[item.ID] {
					work = append(work, item)
				}
			}
		}
		return writeJSON(w, map[string]any{"data": work})
	}
	if jsonOutput && command == "board" {
		return writeJSON(w, map[string]any{"data": boardView(value)})
	}
	if jsonOutput && command != "collect" {
		return writeJSON(w, raw)
	}
	return renderSnapshot(w, value, command, jsonOutput)
}
