// Package output bounds subprocess output and truncates transcript text.
package output

import (
	"bytes"
	"strings"
	"sync"
)

type Tail struct {
	mu    sync.Mutex
	data  []byte
	Limit int
}

func (b *Tail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = append(b.data, p...)
	if len(b.data) > b.Limit {
		b.data = bytes.Clone(b.data[len(b.data)-b.Limit:])
	}
	return len(p), nil
}

func (b *Tail) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.ToValidUTF8(string(b.data), "�")
}

func Truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func (b *Tail) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = nil
}
