package agentstartup

import (
	"bytes"
	"io"
	"sync"
	"time"
)

type antigravityInput struct {
	pty          io.Writer
	startupUntil time.Time
	mu           sync.Mutex
	authorizing  bool
	exchangeEnds time.Time
}

func (i *antigravityInput) Write(data []byte) (int, error) {
	if bytes.ContainsAny(data, "\r\n") {
		i.mu.Lock()
		now := time.Now()
		if i.authorizing && i.exchangeEnds.IsZero() && now.Before(i.startupUntil) {
			i.exchangeEnds = now.Add(AntigravityExchangeWait)
		}
		i.mu.Unlock()
	}
	return i.pty.Write(data)
}

func (i *antigravityInput) setAuthorizing(value bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.authorizing = value
}

func (i *antigravityInput) exchangeDeadline() time.Time {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.exchangeEnds
}
