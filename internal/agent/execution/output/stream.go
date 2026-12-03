package output

import (
	"bytes"
	"fmt"
	"strings"
)

// Stream consumes LF-delimited native events. Unicode separators inside JSON strings are data.
type Stream struct {
	Provider                  string
	Text                      Tail
	Complete, Failed, Invalid bool
	ActiveTools               bool
	pending                   []byte
	consume                   func(*Stream, []byte)
}

func NewStream(provider string, consume func(*Stream, []byte)) *Stream {
	return &Stream{Provider: provider, Text: Tail{Limit: 32000}, consume: consume}
}

func (p *Stream) Write(data []byte) (int, error) {
	p.pending = append(p.pending, data...)
	for {
		i := bytes.IndexByte(p.pending, '\n')
		if i < 0 {
			break
		}
		if i > 4*1024*1024 {
			p.Invalid = true
		} else {
			p.consumeLine(p.pending[:i])
		}
		p.pending = p.pending[i+1:]
	}
	if len(p.pending) > 4*1024*1024 {
		p.Invalid = true
		p.pending = nil
	}
	return len(data), nil
}

func (p *Stream) Finish() {
	p.consumeLine(p.pending)
	p.pending = nil
}

func (p *Stream) Bind(id string) {
	if id == "" || len(id) > 300 || strings.ContainsAny(id, "\x00\r\n") {
		p.Invalid = true
		return
	}
	if p.Provider != "" && id != p.Provider {
		p.Invalid = true
		return
	}
	p.Provider = id
}

func (p *Stream) Validate() error {
	if p.Invalid || p.Provider == "" {
		return fmt.Errorf("INVALID_EXECUTOR_EVENT_STREAM")
	}
	if p.Failed {
		return fmt.Errorf("EXECUTOR_REPORTED_FAILURE")
	}
	if !p.Complete || p.ActiveTools || strings.TrimSpace(p.Text.String()) == "" {
		return fmt.Errorf("EXECUTOR_COMPLETION_UNCONFIRMED")
	}
	return nil
}

func (p *Stream) consumeLine(line []byte) {
	if len(bytes.TrimSpace(line)) != 0 {
		p.consume(p, line)
	}
}
