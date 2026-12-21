package swarm

import (
	"sync"
	"sync/atomic"
	"time"
)

const (
	EventMessageCreated  = "message.created"
	EventMemberUpdated   = "member.updated"
	EventTaskUpdated     = "task.updated"
	EventArtifactCreated = "artifact.created"
	EventArtifactUpdated = "artifact.updated"
	EventArtifactDeleted = "artifact.deleted"
	EventCronFired       = "cron.fired"
	EventCronUpdated     = "cron.updated"
	EventSwarmUpdated    = "swarm.updated"
	EventResyncRequired  = "resync.required"

	defaultEventBufferSize = 64
)

// Event is a lightweight real-time notification broadcast per Swarm.
type Event struct {
	Type      string `json:"type"`
	SwarmID   string `json:"swarmId"`
	Seq       int64  `json:"seq"`
	CreatedMS int64  `json:"createdMs"`
	Payload   any    `json:"payload,omitempty"`
	Resync    bool   `json:"resync,omitempty"`
}

type eventSubscriber struct {
	mu           sync.Mutex
	ch           chan Event
	capacity     int
	closed       bool
	resyncQueued bool
}

// EventHub provides lock-safe, non-blocking per-swarm in-memory pub/sub.
// Slow subscribers never block publishers; when a subscriber buffer fills up,
// incoming events are dropped and a resync.required marker is queued so the
// consumer can reload a fresh snapshot.
type EventHub struct {
	mu      sync.RWMutex
	subs    map[string]map[*eventSubscriber]struct{}
	bufSize int
	seq     atomic.Int64
	dropped atomic.Int64
	now     func() time.Time
}

// NewEventHub constructs an EventHub with a default per-subscriber buffer.
func NewEventHub(bufSize int) *EventHub {
	if bufSize <= 0 {
		bufSize = defaultEventBufferSize
	}
	return &EventHub{
		subs:    make(map[string]map[*eventSubscriber]struct{}),
		bufSize: bufSize,
		now:     time.Now,
	}
}

// Subscribe registers a listener for swarmID using the hub's default buffer size.
func (h *EventHub) Subscribe(swarmID string) (<-chan Event, func()) {
	return h.SubscribeWithBuffer(swarmID, h.bufSize)
}

// SubscribeWithBuffer registers a listener for swarmID with an explicit event buffer size.
// An extra slot is reserved internally for a resync.required marker on overflow.
func (h *EventHub) SubscribeWithBuffer(swarmID string, bufSize int) (<-chan Event, func()) {
	if bufSize <= 0 {
		bufSize = h.bufSize
	}
	sub := &eventSubscriber{
		// +1 reserves space for a resync marker without blocking the publisher.
		ch:       make(chan Event, bufSize+1),
		capacity: bufSize,
	}

	h.mu.Lock()
	if h.subs[swarmID] == nil {
		h.subs[swarmID] = make(map[*eventSubscriber]struct{})
	}
	h.subs[swarmID][sub] = struct{}{}
	h.mu.Unlock()

	cancel := func() {
		h.mu.Lock()
		if group := h.subs[swarmID]; group != nil {
			delete(group, sub)
			if len(group) == 0 {
				delete(h.subs, swarmID)
			}
		}
		h.mu.Unlock()

		sub.mu.Lock()
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
		sub.mu.Unlock()
	}
	return sub.ch, cancel
}

// Publish broadcasts an event to all subscribers of swarmID without blocking.
func (h *EventHub) Publish(swarmID, eventType string, payload any) Event {
	nowMS := time.Now().UnixMilli()
	if h != nil && h.now != nil {
		nowMS = h.now().UnixMilli()
	}
	ev := Event{
		Type:      eventType,
		SwarmID:   swarmID,
		Seq:       h.seq.Add(1),
		CreatedMS: nowMS,
		Payload:   payload,
	}

	h.mu.RLock()
	group := h.subs[swarmID]
	for sub := range group {
		h.deliver(sub, ev)
	}
	h.mu.RUnlock()
	return ev
}

func (h *EventHub) deliver(sub *eventSubscriber, ev Event) {
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if sub.closed {
		return
	}
	if len(sub.ch) < sub.capacity {
		sub.resyncQueued = false
		select {
		case sub.ch <- ev:
			return
		default:
		}
	}
	h.dropped.Add(1)
	if !sub.resyncQueued {
		sub.resyncQueued = true
		resyncEv := Event{
			Type:      EventResyncRequired,
			SwarmID:   ev.SwarmID,
			Seq:       ev.Seq,
			CreatedMS: ev.CreatedMS,
			Resync:    true,
		}
		select {
		case sub.ch <- resyncEv:
		default:
		}
	}
}

// SubscriberCount reports the number of active subscribers for swarmID.
func (h *EventHub) SubscriberCount(swarmID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.subs[swarmID])
}

// DroppedCount returns the total number of events dropped due to slow consumers.
func (h *EventHub) DroppedCount() int64 {
	return h.dropped.Load()
}
