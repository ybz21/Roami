// Package inbox serves notifications and their delivery channels.
package inbox

type Handler struct {
	Events *EventHub
	Inbox  *InboxStore
	Push   *PushStore
	Prefs  interface{ Get() map[string]any }
}

func (a *Handler) PublishSessionEvent(p PushPayload) {
	p.ID = a.Inbox.Publish(p.Type, p.Session, p.Label, p.Body)
	p.Badge = a.Inbox.Unread()
	a.Push.Broadcast(p)
	a.Events.Broadcast(p)
}
