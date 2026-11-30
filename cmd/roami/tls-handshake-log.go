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
	timer      *time.Timer
	stopping   bool
	additional uint64
	lastPeer   string
	lastAt     time.Time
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
	if l.stopping {
		l.sink.Print(line)
		return len(p), nil
	}
	if l.timer != nil {
		l.additional++
		l.lastPeer = peer
		l.lastAt = time.Now()
		return len(p), nil
	}

	l.sink.Printf("%s (loopback certificate rejection; repeats summarized after %s)", line, l.window)
	l.timer = time.AfterFunc(l.window, l.endWindow)
	return len(p), nil
}

func (l *tlsHandshakeLog) endWindow() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.timer = nil
	l.writeSummary("")
}

func (l *tlsHandshakeLog) stopSummarizing() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stopping = true
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.writeSummary(" (server stopping)")
}

func (l *tlsHandshakeLog) writeSummary(suffix string) {
	if l.additional != 0 {
		l.sink.Printf("http: TLS handshake error summary: %d additional loopback certificate rejections in %s (last from %s at %s): %s%s",
			l.additional, l.window, l.lastPeer, l.lastAt.Format(time.RFC3339Nano), peerUnknownCertificate, suffix)
		l.additional = 0
		l.lastPeer = ""
		l.lastAt = time.Time{}
	}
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
