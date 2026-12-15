package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoopbackCertificateRejection(t *testing.T) {
	for _, tc := range []struct {
		peer, reason string
		match        bool
	}{
		{"127.0.0.1:40344", "remote error: tls: unknown certificate", true},
		{"[::1]:40344", "remote error: tls: unknown certificate", true},
		{"[::ffff:127.0.0.1]:40344", "remote error: tls: unknown certificate", true},
		{"192.0.2.1:40344", "remote error: tls: unknown certificate", false},
		{"[2001:db8::1]:40344", "remote error: tls: unknown certificate", false},
		{"localhost:40344", "remote error: tls: unknown certificate", false},
		{"127.0.0.1:unknown", "remote error: tls: unknown certificate", false},
		{"127.0.0.1:40344", "remote error: tls: unknown certificate authority", false},
		{"127.0.0.1:40344", "remote error: tls: bad certificate", false},
		{"127.0.0.1:40344", "tls: unknown certificate", false},
		{"127.0.0.1:40344", "EOF", false},
	} {
		line := "http: TLS handshake error from " + tc.peer + ": " + tc.reason
		if peer, ok := loopbackCertificateRejection(line); ok != tc.match || (ok && peer != tc.peer) {
			t.Errorf("%q matched peer %q, ok=%t", line, peer, ok)
		}
	}
}

func TestTLSLoopbackCertificateDiagnostics(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := ensureSelfSignedCert(certPath, keyPath, nil); err != nil {
		t.Fatal(err)
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := os.ReadFile(filepath.Join(dir, "ca-cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("could not load the fixture CA")
	}

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lines := make(tlsLogLines, 16)
	diagnostics := &tlsHandshakeLog{sink: log.New(lines, "", 0), window: 2 * time.Second}
	srv := &http.Server{
		Handler:   http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
	}
	serveDone := make(chan error, 1)
	go func() {
		defer close(serveDone)
		serveDone <- serveTLSListenerWithRedirect(ln, srv, diagnostics)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		_ = srv.Close()
		<-serveDone
	})
	addr := ln.Addr().String()
	expectLog := func(want string) {
		t.Helper()
		select {
		case line := <-lines:
			if !strings.Contains(line, want) {
				t.Fatalf("log %q does not contain %q", line, want)
			}
			t.Log(strings.TrimSpace(line))
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for log containing %q", want)
		}
	}
	exchange := func(send func(*net.TCPConn)) string { return exchangeTLSFixture(t, addr, send) }
	sendCertificateRejection := func(conn *net.TCPConn) {
		rejectTLSFixtureCertificate(t, conn)
	}
	first := exchange(sendCertificateRejection)
	expectLog("from " + first + ": remote error: tls: unknown certificate (loopback certificate rejection;")
	exchange(sendCertificateRejection)
	last := exchange(sendCertificateRejection)
	eofPeer := exchange(func(conn *net.TCPConn) {
		// A TLS record containing a truncated ClientHello header, followed by EOF.
		if _, err := conn.Write([]byte{0x16, 0x03, 0x03, 0x00, 0x03, 0x01, 0x00, 0x00}); err != nil {
			t.Fatal(err)
		}
		if err := conn.CloseWrite(); err != nil {
			t.Fatal(err)
		}
	})
	expectLog("from " + eofPeer + ": EOF")
	expectLog("http: TLS handshake error summary: 2 additional loopback certificate rejections in 2s (last from " + last + " at ")

	request := func(scheme string, config *tls.Config) (*http.Response, error) {
		transport := &http.Transport{TLSClientConfig: config, ForceAttemptHTTP2: true}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}}
		res, err := client.Get(scheme + "://" + addr + "/probe?x=1")
		if err == nil {
			res.Body.Close()
		}
		return res, err
	}
	res, err := request("https", &tls.Config{RootCAs: roots})
	if err != nil || res.StatusCode != http.StatusNoContent || res.ProtoMajor != 2 {
		t.Fatalf("verified HTTPS response = %v, %v", res, err)
	}
	t.Logf("trusted CA and matching IP SAN: %s %s", res.Proto, res.Status)
	res, err = request("http", nil)
	if err != nil || res.StatusCode != http.StatusMovedPermanently || res.Header.Get("Location") != "https://"+addr+"/probe?x=1" {
		t.Fatalf("redirect response = %v, %v", res, err)
	}
	t.Logf("plaintext redirect: %s, path and query preserved", res.Status)

	_, err = request("https", &tls.Config{RootCAs: x509.NewCertPool()})
	var untrusted x509.UnknownAuthorityError
	if !errors.As(err, &untrusted) {
		t.Fatalf("expected unknown CA error, got %v", err)
	}
	t.Log("untrusted CA rejected by client")
	expectLog("remote error: tls: bad certificate")
	_, err = request("https", &tls.Config{RootCAs: roots, ServerName: "wrong-host.invalid"})
	var hostname x509.HostnameError
	if !errors.As(err, &hostname) {
		t.Fatalf("expected hostname error, got %v", err)
	}
	t.Log("trusted CA with mismatched hostname rejected by client")
	expectLog("remote error: tls: bad certificate")
	next := exchange(sendCertificateRejection)
	expectLog("from " + next + ": remote error: tls: unknown certificate (loopback certificate rejection;")

	pending := exchange(sendCertificateRejection)
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-serveDone:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("expected listener error, got %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TLS server did not return its listener error")
	}
	select {
	case line := <-lines:
		if !strings.Contains(line, "1 additional loopback certificate rejections in 2s (last from "+pending+" at ") ||
			!strings.Contains(line, "(server stopping)") {
			t.Fatalf("expected the pending repeat in the listener error summary, got %q", line)
		}
		t.Log(strings.TrimSpace(line))
		t.Log("Pending summary written before the listener error returned")
	default:
		t.Fatal("listener returned before logging its pending summary")
	}
}

func exchangeTLSFixture(t *testing.T, addr string, send func(*net.TCPConn)) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	send(conn.(*net.TCPConn))
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Fatal(err)
	}
	return conn.LocalAddr().String()
}

func rejectTLSFixtureCertificate(t *testing.T, conn *net.TCPConn) {
	t.Helper()
	client := tls.Client(certificateUnknownConn{conn}, &tls.Config{
		RootCAs:    x509.NewCertPool(),
		ServerName: "127.0.0.1",
		MaxVersion: tls.VersionTLS12,
	})
	var untrusted x509.UnknownAuthorityError
	if err := client.Handshake(); !errors.As(err, &untrusted) {
		t.Fatalf("expected unknown CA error, got %v", err)
	}
}

type tlsLogLines chan string

func (l tlsLogLines) Write(p []byte) (int, error) {
	l <- string(p)
	return len(p), nil
}

type certificateUnknownConn struct{ net.Conn }

func (c certificateUnknownConn) Write(p []byte) (int, error) {
	// Replace Go's bad_certificate (42) with certificate_unknown (46) after verification fails.
	if len(p) == 7 && p[0] == 0x15 && p[5] == 0x02 && p[6] == 42 {
		alert := append([]byte(nil), p...)
		alert[6] = 46
		return c.Conn.Write(alert)
	}
	return c.Conn.Write(p)
}
