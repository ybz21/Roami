package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestTLSShutdownFlushesLoopbackCertificateRejections(t *testing.T) {
	const fixtureAddr = "ROAMI_TLS_SHUTDOWN_TEST_ADDR"
	if addr := os.Getenv(fixtureAddr); addr != "" {
		os.Args = []string{os.Args[0], "server", "-addr", addr, "-tls", "-web", os.Getenv("ROAMI_HOME")}
		main()
		return
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}

	root := t.TempDir()
	data := filepath.Join(root, "custom-data")
	configPath := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(configPath, []byte("cluster:\n  mode: hub\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	output, err := os.Create(filepath.Join(root, "server.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	readLog := func() string {
		t.Helper()
		contents, err := os.ReadFile(output.Name())
		if err != nil {
			t.Fatal(err)
		}
		return string(contents)
	}
	const launcher = "../../scripts/dev/isolated-roami.sh"
	instance := filepath.Join(root, "instance")
	t.Cleanup(func() {
		if out, err := exec.Command(launcher, instance, "--stop").CombinedOutput(); err != nil {
			t.Errorf("stop TLS fixture: %v\n%s", err, out)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, launcher, instance, "env",
		"ROAMI_DATA="+data, "ROAMI_CONFIG="+configPath, fixtureAddr+"="+addr,
		exe, "-test.run=^TestTLSShutdownFlushesLoopbackCertificateRejections$")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	caPath := filepath.Join(data, "tls", "ca-cert.pem")
	for {
		ca, _ := os.ReadFile(caPath)
		roots := x509.NewCertPool()
		if roots.AppendCertsFromPEM(ca) {
			dialer := tls.Dialer{Config: &tls.Config{RootCAs: roots}}
			conn, err := dialer.DialContext(ctx, "tcp", addr)
			if err == nil {
				_ = conn.Close()
				break
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("fixture did not serve TLS using CA in custom data directory: %s", readLog())
		case <-time.After(20 * time.Millisecond):
		}
	}
	t.Log("HTTPS verified using the CA generated in ROAMI_DATA/tls")

	reject := func(conn *net.TCPConn) { rejectTLSFixtureCertificate(t, conn) }
	first := exchangeTLSFixture(t, addr, reject)
	earliest := time.Now()
	last := exchangeTLSFixture(t, addr, reject)
	latest := time.Now()
	before := readLog()
	const summary = "http: TLS handshake error summary:"
	if !strings.Contains(before, "TLS handshake error from "+first+": "+peerUnknownCertificate) ||
		strings.Contains(before, last) || strings.Contains(before, summary) {
		t.Fatalf("expected the first alert and a pending repeat before SIGTERM:\n%s", before)
	}
	t.Logf("First alert from %s logged and repeat from %s pending", first, last)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("expected clean SIGTERM exit: %v\n%s", err, readLog())
	}

	after := readLog()
	want := summary + " 1 additional loopback certificate rejections in 30s (last from " + last + " at "
	_, rest, ok := strings.Cut(after, want)
	stamp, _, closed := strings.Cut(rest, "): "+peerUnknownCertificate+" (server stopping)")
	if !ok || !closed || strings.Count(after, summary) != 1 {
		t.Fatalf("expected one shutdown summary with the last peer:\n%s", after)
	}
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || at.Before(earliest) || at.After(latest) {
		t.Fatalf("last alert timestamp %q outside %s to %s", stamp, earliest, latest)
	}
	line, _, _ := strings.Cut(rest, "\n")
	t.Log(want + line)
	t.Log("SIGTERM exited with status 0 before the 30s window elapsed")
}
