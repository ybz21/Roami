package agentstartup

import (
	"bufio"
	"reflect"
	"strings"
	"testing"
)

func TestAntigravityStreamBindings(t *testing.T) {
	t.Parallel()
	const old = "88a9e8ea-c52c-4a89-82c2-66ab5c93acdb"
	const next = "b62521c5-5e6f-4db6-820b-83bd888a93af"
	header := "I1130 14:24:21.981527      82 "
	input := strings.Join([]string{
		header + "server.go:1287] Starting conversation update stream for " + old,
		header + "conversation_manager.go:1282] Streaming conversation " + old,
		header + "server.go:1287] Starting conversation update stream for " + next,
		header + "server.go:1287] Starting conversation update stream for " + old,
		header + "conversation_manager.go:1219] Stopping conversation stream",
		header + "conversation_manager.go:1282] Streaming conversation " + next,
		header + "server.go:1287] Starting conversation update stream for " + next,
		header + "server.go:1351] Stream goroutine exited for " + old + ", sending completion signal",
	}, "\n")
	var got []string
	connections := 0
	observeAntigravityStream(bufio.NewScanner(strings.NewReader(input)), func() { connections++ }, func(id string) bool {
		got = append(got, id)
		return true
	})
	if want := []string{old, "", next, ""}; !reflect.DeepEqual(got, want) || connections != 1 {
		t.Fatalf("bindings %v, source connections %d", got, connections)
	}
}

func TestAntigravityReadyWithModelOnShortcutLine(t *testing.T) {
	t.Parallel()
	var screen antigravityScreen
	for _, capture := range []string{
		">\n? for shortcuts                            Gemini 3.1 Pro · low",
		"Antigravity CLI 1.5.18\n────────\n>\n────────\nuser-status",
	} {
		failure, ready, interaction := screen.classify(capture)
		if failure != Pending || !ready || interaction != Pending {
			t.Fatalf("screen result: %v %t %v", failure, ready, interaction)
		}
	}
}

func TestAntigravityVersionSupportsLogFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"1.5.15", false},
		{"1.5.17", false},
		{"1.5.18", true},
		{"1.5.20", true},
		{"1.5.27\n", true},
		{"v1.5.27-rc1", true},
		{"1.6.0", true},
		{"2.0.0", true},
		{"0.9.99", false},
		{"", false},
		{"dev", false},
	} {
		if got := antigravityVersionSupportsLogFile(tc.raw); got != tc.want {
			t.Fatalf("antigravityVersionSupportsLogFile(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
