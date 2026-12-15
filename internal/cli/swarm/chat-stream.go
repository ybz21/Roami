package swarm

import (
	"bufio"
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
)

type snapshotEvent struct {
	ID      int64           `json:"id"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

type messageEvent struct {
	SwarmID  string   `json:"swarmId"`
	Sequence int64    `json:"sequence"`
	Post     chatPost `json:"post"`
}

func applySnapshotDelta(current map[string]json.RawMessage, raw json.RawMessage) error {
	var patch struct {
		Fields  map[string]json.RawMessage
		Items   map[string]map[int]json.RawMessage
		Removed []string
	}
	if err := json.Unmarshal(raw, &patch); err != nil {
		return err
	}
	for key, field := range patch.Fields {
		current[key] = field
	}
	for _, key := range patch.Removed {
		delete(current, key)
	}
	for key, updates := range patch.Items {
		var items []json.RawMessage
		if err := json.Unmarshal(current[key], &items); err != nil {
			return err
		}
		for index, item := range updates {
			if index < 0 || index >= len(items) {
				return fmt.Errorf("SWARM_EVENT_ITEM_MISMATCH")
			}
			items[index] = item
		}
		value, err := json.Marshal(items)
		if err != nil {
			return err
		}
		current[key] = value
	}
	return nil
}

func consumeSnapshots(reader io.Reader, cursor *int64, groupID string, consume func(snapshot, snapshotEvent) error) error {
	return consumeStreamEvents(reader, cursor, groupID, consume, nil)
}

func consumeStreamEvents(reader io.Reader, cursor *int64, groupID string, consume func(snapshot, snapshotEvent) error, onMessage func(messageEvent) error) error {
	lines := bufio.NewReader(reader)
	var current map[string]json.RawMessage
	var pending struct {
		id     int64
		page   int
		base   *int64
		chunks strings.Builder
	}
	data := []string{}
	flush := func() error {
		if len(data) == 0 {
			return nil
		}
		raw := strings.Join(data, "\n")
		data = nil
		var event snapshotEvent
		if err := json.Unmarshal([]byte(raw), &event); err != nil {
			return fmt.Errorf("invalid swarm event: %w", err)
		}
		if event.Kind == "swarm.message" {
			if onMessage == nil {
				return nil
			}
			var msg messageEvent
			if err := json.Unmarshal(event.Payload, &msg); err != nil {
				return fmt.Errorf("invalid swarm message event: %w", err)
			}
			if msg.SwarmID != "" && msg.SwarmID != groupID {
				return fmt.Errorf("SWARM_EVENT_ID_MISMATCH")
			}
			if msg.Sequence == 0 {
				msg.Sequence = event.ID
			}
			// Incremental message events do not advance snapshot base cursor so swarm.delta stays aligned.
			return onMessage(msg)
		}
		if event.ID <= *cursor {
			return nil
		}
		var base *int64
		incremental := event.Kind != "swarm.snapshot"
		switch event.Kind {
		case "swarm.delta":
			var delta struct {
				Base  int64
				Patch json.RawMessage
			}
			if err := json.Unmarshal(event.Payload, &delta); err != nil {
				return err
			}
			base, event.Payload = &delta.Base, delta.Patch
		case "swarm.snapshot.page":
			var page struct {
				Base  *int64
				Page  int
				Chunk string
				Final bool
			}
			if err := json.Unmarshal(event.Payload, &page); err != nil {
				return err
			}
			if page.Page == 0 {
				pending.id, pending.page, pending.base = event.ID, 0, page.Base
				pending.chunks.Reset()
			}
			if pending.id != event.ID || pending.page != page.Page ||
				(pending.base == nil) != (page.Base == nil) ||
				page.Base != nil && *pending.base != *page.Base {
				return fmt.Errorf("SWARM_EVENT_PAGE_MISMATCH")
			}
			pending.page++
			pending.chunks.WriteString(page.Chunk)
			if !page.Final {
				return nil
			}
			base, event.Payload = pending.base, []byte(pending.chunks.String())
			pending.chunks.Reset()
		case "swarm.snapshot":
		default:
			return nil
		}
		if base != nil {
			if *base != *cursor || current == nil {
				return fmt.Errorf("SWARM_EVENT_BASE_MISMATCH")
			}
			if err := applySnapshotDelta(current, event.Payload); err != nil {
				return err
			}
			event.Payload, _ = json.Marshal(current)
		} else {
			current = nil
			if err := json.Unmarshal(event.Payload, &current); err != nil {
				return err
			}
		}
		event.Kind = "swarm.snapshot"
		var value snapshot
		if err := json.Unmarshal(event.Payload, &value); err != nil {
			return err
		}
		if value.ID != groupID || incremental && value.Sequence != event.ID {
			return fmt.Errorf("SWARM_EVENT_ID_MISMATCH")
		}
		if err := consume(value, event); err != nil {
			return err
		}
		*cursor = event.ID
		return nil
	}
	for {
		raw, err := lines.ReadString('\n')
		line := strings.TrimRight(raw, "\r\n")
		if line == "" {
			if flushErr := flush(); flushErr != nil {
				return flushErr
			}
		} else if strings.HasPrefix(line, "data:") {
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if err := flush(); err != nil {
		return err
	}
	return io.EOF
}
func followSnapshots(ctx context.Context, client *runtimeClient, path string, initial snapshot, consume func(snapshot, snapshotEvent) error) error {
	return followStreamEvents(ctx, client, path, initial, consume, nil)
}

func followStreamEvents(ctx context.Context, client *runtimeClient, path string, initial snapshot, consume func(snapshot, snapshotEvent) error, onMessage func(messageEvent) error) error {
	cursor := initial.Sequence
	delay := time.Second
	for {
		response, err := client.open(ctx, "GET", path+"/events?format=delta&after="+url.QueryEscape(strconv.FormatInt(cursor, 10)), nil)
		before := cursor
		var renderError error
		if err == nil {
			if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
				response.Body.Close()
				return fmt.Errorf("INVALID_SWARM_EVENT_STREAM")
			}
			var msgCallback func(messageEvent) error
			if onMessage != nil {
				msgCallback = func(msg messageEvent) error {
					renderError = onMessage(msg)
					return renderError
				}
			}
			err = consumeStreamEvents(response.Body, &cursor, initial.ID, func(value snapshot, event snapshotEvent) error {
				renderError = consume(value, event)
				return renderError
			}, msgCallback)
			response.Body.Close()
		}
		if ctx.Err() != nil {
			return nil
		}
		if renderError != nil {
			return renderError
		}
		var rejection *runtimeError
		if errors.As(err, &rejection) && rejection.status < 500 {
			return err
		}
		if cursor > before {
			delay = time.Second
		}
		fmt.Fprintf(os.Stderr, "团队事件连接中断，%s 后重连；Ctrl-C 退出。\n", delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		delay = min(delay*2, 30*time.Second)
	}
}
func followView(ctx context.Context, client *runtimeClient, path string, initial snapshot, command string, w io.Writer, jsonOutput bool) error {
	writeView := func(value snapshot, sequence int64, raw json.RawMessage) error {
		var data any = raw
		if command == "board" {
			data = boardView(value)
		}
		return writeJSON(w, map[string]any{"id": sequence, "kind": "swarm." + command, "data": data})
	}
	if jsonOutput {
		raw, _ := json.Marshal(initial)
		if err := writeView(initial, initial.Sequence, raw); err != nil {
			return err
		}
	} else if err := renderSnapshot(w, initial, command, false); err != nil {
		return err
	}
	fingerprint := func(value snapshot) string {
		value.Posts = nil
		value.MainMessages = nil
		value.Sequence = 0
		raw, _ := json.Marshal(value)
		return string(raw)
	}
	previous := fingerprint(initial)
	return followSnapshots(ctx, client, path, initial, func(value snapshot, event snapshotEvent) error {
		current := fingerprint(value)
		if current == previous {
			return nil
		}
		if jsonOutput {
			if err := writeView(value, event.ID, event.Payload); err != nil {
				return err
			}
		} else if err := renderSnapshot(w, value, command, false); err != nil {
			return err
		}
		previous = current
		return nil
	})
}
