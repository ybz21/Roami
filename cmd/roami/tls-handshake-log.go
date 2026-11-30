package main

import (
	"log"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const peerUnknownCertificate = "remote error: tls: unknown certificate"

type tlsHandshakeLog struct {
	sink   *log.Logger
	window time.Duration

	mu         sync.Mutex
	active     bool
	additional uint64
	lastPeer   string
	lastAt     time.Time
}

func newTLSHandshakeLogger(sink *log.Logger, window time.Duration) *log.Logger {
	return log.New(&tlsHandshakeLog{sink: sink, window: window}, "", 0)
}

func (l *tlsHandshakeLog) Write(p []byte) (int, error) {
	line := strings.TrimSuffix(string(p), "\n")
	peer, ok := loopbackCertificateRejection(line)
	if !ok {
		l.sink.Print(string(p))
		return len(p), nil
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.active {
		l.additional++
		l.lastPeer = peer
		l.lastAt = time.Now()
		return len(p), nil
	}

	l.active = true
	l.sink.Printf("%s (loopback certificate rejection; repeats summarized after %s)", line, l.window)
	time.AfterFunc(l.window, l.endWindow)
	return len(p), nil
}

func (l *tlsHandshakeLog) endWindow() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.additional != 0 {
		l.sink.Printf("http: TLS handshake error summary: %d additional loopback certificate rejections in %s (last from %s at %s): %s",
			l.additional, l.window, l.lastPeer, l.lastAt.Format(time.RFC3339Nano), peerUnknownCertificate)
		l.additional = 0
		l.lastPeer = ""
		l.lastAt = time.Time{}
	}
	l.active = false
}

// net/http exposes the handshake failure through ErrorLog as text. Pass through unfamiliar lines.
func loopbackCertificateRejection(line string) (string, bool) {
	const prefix = "http: TLS handshake error from "
	line, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return "", false
	}
	peer, ok := strings.CutSuffix(line, ": "+peerUnknownCertificate)
	if !ok {
		return "", false
	}
	addr, err := netip.ParseAddrPort(peer)
	return peer, err == nil && addr.Addr().Unmap().IsLoopback()
}
