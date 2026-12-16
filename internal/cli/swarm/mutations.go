package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/terminal/tmux"
)

func isMutation(command string) bool {
	switch command {
	case "migrate", "plan", "control", "member-rollover", "member-add", "member-register", "member-lifecycle", "dependencies", "say", "post", "pause", "resume", "stop", "archive":
		return true
	}
	return false
}
func createSwarm(ctx context.Context, o commandOptions, w io.Writer, jsonOutput bool) error {
	if err := o.arguments(1, 1); err != nil {
		return err
	}
	key, err := o.required("key")
	if err != nil {
		return fmt.Errorf("swarm creation requires --key")
	}
	goal, err := o.required("goal")
	if err != nil {
		return err
	}
	body := map[string]any{"name": o.args[0], "commandKey": key, "goal": goal, "mainConversationId": o.value("main-conversation")}
	if dir := o.value("dir"); dir != "" {
		body["target"] = map[string]any{"kind": "new_session", "directory": dir}
	}
	raw, err := requestHuman(ctx, "/v1/swarms", body)
	if err != nil {
		return err
	}
	return renderReceipt(w, raw, jsonOutput)
}
func readRequest(path string, input io.Reader) (map[string]any, error) {
	reader := input
	if path != "-" {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		reader = file
	}
	raw, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > 1<<20 {
		return nil, fmt.Errorf("SWARM_REQUEST_TOO_LARGE")
	}
	var body map[string]any
	if err = json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	if body == nil {
		return nil, fmt.Errorf("request must be a JSON object")
	}
	return body, nil
}
func requestIdentity(command string, body map[string]any) error {
	key, ok := body["commandKey"].(string)
	if !ok || strings.TrimSpace(key) == "" {
		return fmt.Errorf("commandKey is required")
	}
	if command == "say" || command == "post" || command == "member-rollover" {
		return nil
	}
	revision, ok := body["expectedRevision"].(float64)
	if !ok || revision < 1 || revision != float64(int(revision)) {
		return fmt.Errorf("expectedRevision must be a positive integer")
	}
	return nil
}
func dependencyFlags(o commandOptions) ([]dependency, error) {
	values := []dependency{}
	seen := map[string]bool{}
	for _, value := range o.values["depends-on"] {
		at := strings.LastIndex(value, "@")
		if at < 1 {
			return nil, fmt.Errorf("dependency must be member@revision[#artifact-id]: %s", value)
		}
		member := value[:at]
		revision, artifact, hasArtifact := strings.Cut(value[at+1:], "#")
		if hasArtifact && strings.TrimSpace(artifact) == "" {
			return nil, fmt.Errorf("artifact ID is required after #: %s", value)
		}
		number, err := strconv.Atoi(revision)
		if err != nil || number < 1 {
			return nil, fmt.Errorf("invalid dependency revision: %s", value)
		}
		if seen[member] {
			return nil, fmt.Errorf("duplicate dependency: %s", member)
		}
		seen[member] = true
		values = append(values, dependency{Member: member, Revision: number, ArtifactID: artifact})
	}
	return values, nil
}
func mutateSwarm(ctx context.Context, rt runtime.Runtime, command, path string, o commandOptions, w io.Writer, input io.Reader, jsonOutput bool) error {
	// This marker only restricts shell callers; it never grants an Agent identity.
	if command == "say" && os.Getenv("ROAMI_AGENT_CALLER_ROLE") != "" {
		return fmt.Errorf("AGENT_MESSAGE_IDENTITY_REQUIRED: use the registered roami swarm post --input JSON operation directly, without cd or shell wrappers; public swarm say is for human messages")
	}
	if command == "member-rollover" {
		if err := o.arguments(2, 2); err != nil {
			return err
		}
		file, err := o.required("file")
		if err != nil {
			return fmt.Errorf("member rollover requires --file JSON|-")
		}
		body, err := readRequest(file, input)
		if err != nil {
			return err
		}
		if err = requestIdentity(command, body); err != nil {
			return err
		}
		raw, err := requestHuman(ctx, path+"/members/"+url.PathEscape(o.args[1])+"/context-rollover", body)
		if err != nil {
			return err
		}
		return renderReceipt(w, raw, jsonOutput)
	}
	// Autonomous persistent member shortcut: inside a managed member pane,
	// `roami swarm say [SWARM_ID] "message"` (group chat, supports @teammate) or
	// `roami swarm say --to <teammate|main> "message"` (private DM) auto-identifies
	// the member over the local Unix socket without interactive web login.
	if command == "say" && o.value("file") == "" && o.value("task-revision") == "" && os.Getenv("ROAMI_PANE") != "" && (path == "" || o.value("key") == "" || os.Getenv("ROAMI_AGENT_LAUNCH") != "") {
		text := ""
		if path == "" && len(o.args) == 1 {
			text = o.args[0]
		} else if len(o.args) >= 2 {
			text = o.args[1]
		}
		if strings.TrimSpace(text) == "" {
			return fmt.Errorf("message text is required")
		}
		client, err := newRuntimeClient(rt)
		if err != nil {
			return err
		}
		defer client.close()
		swarmID := strings.TrimPrefix(path, "/v1/swarms/")
		session, discoverErr := client.discoverMemberSession(ctx, swarmID)
		if discoverErr == nil {
			key := o.value("key")
			if key == "" {
				key = fmt.Sprintf("member-say-%d", time.Now().UnixNano())
			}
			memberBody := map[string]any{
				"commandKey":   key,
				"text":         text,
				"taskId":       session.TaskID,
				"runId":        session.RunID,
				"taskRevision": session.TaskRevision,
			}
			if to := o.value("to"); to != "" {
				memberBody["audience"] = "member"
				memberBody["recipient"] = to
			}
			for _, field := range []struct{ flag, key string }{{"kind", "kind"}, {"message-key", "messageKey"}, {"recipient-member", "recipientMemberId"}} {
				if value := o.value(field.flag); value != "" {
					memberBody[field.key] = value
				}
			}
			if o.value("reply-to") != "" {
				value, err := o.positive("reply-to")
				if err != nil {
					return err
				}
				memberBody["replyTo"] = value
			}
			memberPath, err := swarmPath(session.SwarmID)
			if err != nil {
				return err
			}
			raw, err := client.requestMemberWithCredential(ctx, memberPath, "/member-posts", memberBody, session.Credential)
			if err != nil {
				return err
			}
			return renderReceipt(w, raw, jsonOutput)
		}
		var rejected *runtimeError
		if path == "" || !errors.As(discoverErr, &rejected) || (rejected.status != 403 && rejected.status != 404) {
			return discoverErr
		}
	}
	if path == "" {
		return fmt.Errorf("managed swarm ID required (sw-...)")
	}
	var body map[string]any
	var err error
	suffix := map[string]string{"migrate": "execution-migrations", "member-register": "members", "member-lifecycle": "members/lifecycle", "member-add": "plan", "plan": "plan", "dependencies": "dependencies", "control": "control", "say": "messages", "post": "member-posts", "pause": "control", "resume": "control", "stop": "control", "archive": "control"}[command]
	if file := o.value("file"); file != "" {
		if len(o.values) > 1 || o.switches["integration"] || o.switches["clear"] {
			return fmt.Errorf("--file contains the full request; do not mix it with other request options")
		}
		body, err = readRequest(file, input)
		if err != nil {
			return err
		}
		if err = requestIdentity(command, body); err != nil {
			return err
		}
	}
	if body == nil {
		if command == "migrate" || command == "plan" || command == "control" || command == "member-lifecycle" {
			return fmt.Errorf("%s requires --file <request.json>", command)
		}
		key, err := o.required("key")
		if err != nil {
			return err
		}
		body = map[string]any{"commandKey": key}
		if command != "say" && command != "post" {
			revision, err := o.positive("revision")
			if err != nil {
				return err
			}
			body["expectedRevision"] = revision
		}
		switch command {
		case "pause", "resume", "stop", "archive":
			body["action"] = command
		case "member-add", "member-register":
			executor, err := o.required("executor")
			if err != nil {
				return err
			}
			if executor == "roami" {
				executor = "native"
			}
			if runner := agent.Get(executor); executor != "native" && (runner == nil || runner.Kind() != executor) {
				return fmt.Errorf("unsupported executor: %s", executor)
			}
			if command == "member-register" {
				duty, err := o.required("duty")
				if err != nil {
					return err
				}
				body["members"] = []any{map[string]any{"name": o.args[1], "executor": executor, "duty": duty}}
				break
			}
			goal, err := o.required("goal")
			if err != nil {
				return err
			}
			acceptance, err := o.required("acceptance")
			if err != nil {
				return err
			}
			deps, err := dependencyFlags(o)
			if err != nil {
				return err
			}
			title := o.value("title")
			if title == "" {
				title = o.args[1]
			}
			item := map[string]any{"member": o.args[1], "executor": executor, "title": title, "goal": goal, "acceptance": acceptance, "integration": o.switches["integration"], "dependencies": deps}
			if id := o.value("member-id"); id != "" {
				item["memberId"] = id
			}
			body["items"] = []any{item}
		case "dependencies":
			deps, err := dependencyFlags(o)
			if err != nil {
				return err
			}
			if len(deps) == 0 && !o.switches["clear"] {
				return fmt.Errorf("use --depends-on or explicitly --clear")
			}
			if len(deps) > 0 && o.switches["clear"] {
				return fmt.Errorf("--clear cannot be mixed with --depends-on")
			}
			body["dependencies"] = deps
		case "say", "post":
			if strings.TrimSpace(o.args[1]) == "" {
				return fmt.Errorf("message text is required")
			}
			body["text"] = o.args[1]
			if command == "post" {
				for _, field := range []struct{ flag, key string }{{"task", "taskId"}, {"run", "runId"}} {
					value, err := o.required(field.flag)
					if err != nil {
						return err
					}
					body[field.key] = value
				}
				revision, err := o.positive("task-revision")
				if err != nil {
					return err
				}
				body["taskRevision"] = revision
				for _, field := range []struct{ flag, key string }{{"kind", "kind"}, {"message-key", "messageKey"}, {"recipient-member", "recipientMemberId"}} {
					if value := o.value(field.flag); value != "" {
						body[field.key] = value
					}
				}
				if to := o.value("to"); to != "" {
					body["audience"] = "member"
					body["recipient"] = to
				}
				if o.value("reply-to") != "" {
					value, err := o.positive("reply-to")
					if err != nil {
						return err
					}
					body["replyTo"] = value
				}
			} else if target := o.value("to"); target != "" && target != "main" {
				revision, err := o.positive("task-revision")
				if err != nil {
					return err
				}
				body["taskRevision"] = revision
			} else if o.value("task-revision") != "" {
				return fmt.Errorf("--task-revision requires --to <member>")
			}
		default:
			return fmt.Errorf("%s requires --file <request.json>", command)
		}
	}
	client, err := newRuntimeClient(rt)
	if err != nil {
		return err
	}
	defer client.close()
	if o.value("file") == "" && (command == "dependencies" || command == "say" && o.value("to") != "" && o.value("to") != "main") {
		value, _, err := readSnapshot(ctx, client, path)
		if err != nil {
			return err
		}
		selector := o.value("to")
		if command == "dependencies" {
			selector = o.args[1]
		}
		work, err := findWork(value, selector)
		if err != nil {
			return err
		}
		if command == "say" && work.TaskID == "" {
			return fmt.Errorf("SWARM_MEMBER_TASK_REQUIRED: member has not been dispatched")
		}
		body["workId"] = work.ID
	}
	var raw json.RawMessage
	if command == "post" {
		raw, err = client.requestMember(ctx, path, "/"+suffix, body)
	} else {
		raw, err = requestHuman(ctx, path+"/"+suffix, body)
	}
	if err != nil {
		return err
	}
	return renderReceipt(w, raw, jsonOutput)
}
