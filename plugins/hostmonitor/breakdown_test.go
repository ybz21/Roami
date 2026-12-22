package hostmonitor

import (
	"os"
	"runtime"
	"testing"
)

func TestParseZramAndSwapsAndPSI(t *testing.T) {
	orig, compr, memUsed, ok := parseZramMMStat("12884901888 1825361100 2040109465 0 2147483648 12345 678 0\n")
	if !ok || orig != 12884901888 || compr != 1825361100 || memUsed != 2040109465 {
		t.Fatalf("parseZramMMStat got %d %d %d ok=%v", orig, compr, memUsed, ok)
	}
	if alg := parseZramCompAlgorithm("lzo lzo-rle lz4 lz4hc [zstd]\n"); alg != "zstd" {
		t.Fatalf("parseZramCompAlgorithm = %q, want zstd", alg)
	}

	swaps := "Filename\t\t\t\tType\t\tSize\t\tUsed\t\tPriority\n" +
		"/dev/zram0                              partition\t16252924\t12582912\t100\n" +
		"/swap.img                               file\t\t8388608\t\t5242880\t\t-2\n"
	ds := parseProcSwaps(swaps)
	if ds.Total != 8388608*1024 || ds.Used != 5242880*1024 {
		t.Fatalf("disk swap mismatch: %+v", ds)
	}
	if ds.UsagePercent != 62.5 || len(ds.Devices) != 1 || ds.Devices[0] != "/swap.img" {
		t.Fatalf("disk swap percent/devices mismatch: %+v", ds)
	}

	cpuPSI := "some avg10=1.24 avg60=0.85 avg300=0.40 total=123456\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
	s10, s60, f10, ok := parsePSI(cpuPSI)
	if !ok || s10 != 1.2 || s60 != 0.9 || f10 != 0 {
		t.Fatalf("parsePSI cpu got %v %v %v ok=%v", s10, s60, f10, ok)
	}
}

func TestParseProcPIDStatWithParensAndCgroupAndEnviron(t *testing.T) {
	stat := "4242 (chrome (renderer)) S 1000 4242 1000 0 -1 4194304 100 0 0 0 120 30 0 0 20 10 1 0 987654321 0 0\n"
	comm, ppid, utime, stime, nice, startTime, ok := parseProcPIDStat(stat)
	if !ok || comm != "chrome (renderer)" || ppid != 1000 || utime != 120 || stime != 30 || nice != 10 || startTime != 987654321 {
		t.Fatalf("parseProcPIDStat got comm=%q ppid=%d u=%d s=%d nice=%d st=%d ok=%v", comm, ppid, utime, stime, nice, startTime, ok)
	}

	cgPath, scope := parseCgroupScope("0::/user.slice/user-1000.slice/roami-native-pane-abc123.scope\n")
	if cgPath != "/user.slice/user-1000.slice/roami-native-pane-abc123.scope" || scope != "roami-native-pane-abc123.scope" {
		t.Fatalf("parseCgroupScope got %q / %q", cgPath, scope)
	}

	env := []byte("PATH=/usr/bin\x00ROAMI_SESSION=2026-1222-1100-abcd\x00TERM=xterm-256color\x00")
	if got := parseEnvValue(env, "ROAMI_SESSION"); got != "2026-1222-1100-abcd" {
		t.Fatalf("parseEnvValue = %q, want 2026-1222-1100-abcd", got)
	}
}

func TestClassifyProcessProtectsBusinessSessionsAndStrictOrphanWhitelist(t *testing.T) {
	// 1. Live business Agent session in roami-native-pane scope MUST ALWAYS be protected.
	agentInScope := classifyProcess(rawProcess{
		PID:        5001,
		PPID:       2000,
		Name:       "claude",
		Cmdline:    "/usr/local/bin/claude --cwd /tmp/TestSomething",
		ExePath:    "/usr/local/bin/claude",
		CgroupPath: "/user.slice/roami-native-pane-live1.scope",
		PaneScope:  "roami-native-pane-live1.scope",
		RSSBytes:   500 << 20,
	}, 9999, 9998, nil)
	if !agentInScope.Protected || agentInScope.Orphan || agentInScope.Category != CatAgent {
		t.Fatalf("active agent session must be protected & not orphan: %+v", agentInScope)
	}

	// 2. Agent process OUTSIDE pane scope whose args mention /tmp/Test* MUST STILL be protected & NOT orphan!
	agentOutsideScope := classifyProcess(rawProcess{
		PID:      5002,
		PPID:     1,
		Name:     "claude",
		Cmdline:  "/usr/local/bin/claude --cwd /tmp/TestRepo -p fix /tmp/TestCase",
		ExePath:  "/usr/local/bin/claude",
		RSSBytes: 400 << 20,
	}, 9999, 9998, nil)
	if !agentOutsideScope.Protected || agentOutsideScope.Orphan || agentOutsideScope.Category != CatAgent {
		t.Fatalf("agent outside pane scope with /tmp/Test arg must be protected & NOT orphan: %+v", agentOutsideScope)
	}

	// 3. Regular user command whose argument mentions /tmp/Test* MUST NOT be classified as orphan!
	regularCmdWithTmpArg := classifyProcess(rawProcess{
		PID:      5003,
		PPID:     1000,
		Name:     "python3",
		Cmdline:  "/usr/bin/python3 worker.py --workdir /tmp/TestData",
		ExePath:  "/usr/bin/python3",
		RSSBytes: 100 << 20,
	}, 9999, 9998, nil)
	if regularCmdWithTmpArg.Orphan || regularCmdWithTmpArg.Category == CatOrphan {
		t.Fatalf("regular command with /tmp/Test arg must NOT be orphan: %+v", regularCmdWithTmpArg)
	}

	// 4. PID 1 & systemd MUST be protected.
	initProc := classifyProcess(rawProcess{PID: 1, PPID: 0, Name: "systemd", Cmdline: "/sbin/init"}, 9999, 9998, nil)
	if !initProc.Protected {
		t.Fatalf("PID 1 must be protected: %+v", initProc)
	}

	// 5. Active roami-term host MUST be protected.
	activeTerm := classifyProcess(rawProcess{PID: 3001, PPID: 1, Name: "roami-term", Cmdline: "/usr/local/bin/roami-term --socket /run/host-1.sock"}, 9999, 9998, map[int]bool{})
	if !activeTerm.Protected || activeTerm.Orphan || activeTerm.Category != CatTerm {
		t.Fatalf("active roami-term must be protected: %+v", activeTerm)
	}

	// 6. 0-pane draining roami-term IS classified as orphan and NOT protected.
	emptyTerm := classifyProcess(rawProcess{PID: 3002, PPID: 1, Name: "roami-term", Cmdline: "/usr/local/bin/roami-term --socket /run/host-old.sock"}, 9999, 9998, map[int]bool{3002: true})
	if emptyTerm.Protected || !emptyTerm.Orphan || emptyTerm.Category != CatOrphan {
		t.Fatalf("0-pane draining roami-term should be orphan: %+v", emptyTerm)
	}

	// 7. Actual binary executing from /tmp/Test* outside pane scope IS classified as orphan
	// (for roami-term, only when it has 0 active panes in zeroPaneTermPIDs).
	testOrphan := classifyProcess(rawProcess{
		PID:     4001,
		PPID:    1,
		Name:    "roami-term",
		Cmdline: "/tmp/TestNativeHost123/roami-term --socket /tmp/TestNativeHost123/h.sock",
		ExePath: "/tmp/TestNativeHost123/roami-term",
	}, 9999, 9998, map[int]bool{4001: true})
	if testOrphan.Protected || !testOrphan.Orphan || testOrphan.Category != CatOrphan {
		t.Fatalf("0-pane test orphan roami-term should be cleanable: %+v", testOrphan)
	}

	// 7b. Spoofed argv[0] MUST NOT bypass protection when /proc/<pid>/exe points to real agent or roami binary!
	spoofedAgent := classifyProcess(rawProcess{
		PID:     4002,
		PPID:    1,
		Name:    "claude",
		Cmdline: "/tmp/TestSpoof/claude --resume abc",
		ExePath: "/usr/local/bin/claude",
	}, 9999, 9998, nil)
	if !spoofedAgent.Protected || spoofedAgent.Orphan || spoofedAgent.Category != CatAgent {
		t.Fatalf("spoofed argv[0] must not bypass real agent protection: %+v", spoofedAgent)
	}
	spoofedCore := classifyProcess(rawProcess{
		PID:     4003,
		PPID:    1,
		Name:    "roami",
		Cmdline: "/tmp/TestSpoof/roami server",
		ExePath: "/usr/local/bin/roami",
	}, 9999, 9998, nil)
	if !spoofedCore.Protected || spoofedCore.Orphan {
		t.Fatalf("spoofed argv[0] must not bypass real roami-core protection: %+v", spoofedCore)
	}

	// 7c. Path traversal in argv[0] when ExePath is unreadable MUST NOT match orphan whitelist!
	traversalAgent := classifyProcess(rawProcess{
		PID:     4004,
		PPID:    1,
		Name:    "claude",
		Cmdline: "/tmp/Test/../../usr/local/bin/claude --resume x",
		ExePath: "",
	}, 9999, 9998, nil)
	if !traversalAgent.Protected || traversalAgent.Orphan || traversalAgent.Category != CatAgent {
		t.Fatalf("path traversal in argv[0] must not bypass agent protection: %+v", traversalAgent)
	}

	// 8. Chrome renderer is classified as chrome and NOT protected.
	chromeProc := classifyProcess(rawProcess{PID: 6001, PPID: 6000, Name: "chrome", Cmdline: "/usr/bin/chrome --type=renderer"}, 9999, 9998, nil)
	if chromeProc.Protected || chromeProc.Category != CatChrome {
		t.Fatalf("chrome renderer classification wrong: %+v", chromeProc)
	}

	// 9. roami server core process MUST be protected.
	roamiServer := classifyProcess(rawProcess{PID: 7001, PPID: 1, Name: "roami", Cmdline: "/usr/local/bin/roami server --port 8080", ExePath: "/usr/local/bin/roami"}, 9999, 9998, nil)
	if !roamiServer.Protected {
		t.Fatalf("roami server must be protected: %+v", roamiServer)
	}
}

func TestPlanReniceNeverRaisesPriority(t *testing.T) {
	if target, changed := planRenice(0); !changed || target != 10 {
		t.Fatalf("planRenice(0) = %d, %v; want 10, true", target, changed)
	}
	if target, changed := planRenice(-5); !changed || target != 10 {
		t.Fatalf("planRenice(-5) = %d, %v; want 10, true", target, changed)
	}
	if target, changed := planRenice(10); changed || target != 10 {
		t.Fatalf("planRenice(10) = %d, %v; want 10, false", target, changed)
	}
	if target, changed := planRenice(19); changed || target != 19 {
		t.Fatalf("planRenice(19) must not lower nice: got %d, %v", target, changed)
	}
}

func TestVerifyOrphanBeforeKillBlocksRacesAndReuse(t *testing.T) {
	item := OrphanItem{
		PID:       4001,
		PPID:      1,
		StartTime: 123456,
		Name:      "roami-term",
		Cmdline:   "/tmp/TestNativeHost123/roami-term",
		Reason:    "test-tmp-orphan",
	}
	liveOK := rawProcess{
		PID:       4001,
		PPID:      1,
		StartTime: 123456,
		Name:      "roami-term",
		Cmdline:   "/tmp/TestNativeHost123/roami-term",
		ExePath:   "/tmp/TestNativeHost123/roami-term",
	}
	if ok, reason := verifyOrphanBeforeKill(item, liveOK, map[int]bool{4001: true}, 9999, 9998); !ok {
		t.Fatalf("expected valid orphan to pass verification, got %q", reason)
	}

	// PID reuse: StartTime changed!
	reused := liveOK
	reused.StartTime = 999999
	if ok, _ := verifyOrphanBeforeKill(item, reused, map[int]bool{4001: true}, 9999, 9998); ok {
		t.Fatal("expected PID reuse (StartTime mismatch) to be rejected")
	}

	// test-tmp-orphan roami-term regained a pane before SIGTERM (no longer in freshZeroPanePIDs) -> MUST be rejected!
	if ok, _ := verifyOrphanBeforeKill(item, liveOK, map[int]bool{}, 9999, 9998); ok {
		t.Fatal("expected test-tmp-orphan roami-term that regained a pane to be rejected")
	}

	// Zero-pane roami-term re-attached a pane before SIGTERM!
	termItem := OrphanItem{
		PID:       3002,
		PPID:      1,
		StartTime: 77777,
		Name:      "roami-term",
		Cmdline:   "/usr/local/bin/roami-term --socket /run/host-old.sock",
		Reason:    "zero-pane-term-host",
	}
	termLive := rawProcess{
		PID:       3002,
		PPID:      1,
		StartTime: 77777,
		Name:      "roami-term",
		Cmdline:   "/usr/local/bin/roami-term --socket /run/host-old.sock",
		ExePath:   "/usr/local/bin/roami-term",
	}
	if ok, _ := verifyOrphanBeforeKill(termItem, termLive, map[int]bool{}, 9999, 9998); ok {
		t.Fatal("expected roami-term that regained a pane to be rejected")
	}
	if ok, reason := verifyOrphanBeforeKill(termItem, termLive, map[int]bool{3002: true}, 9999, 9998); !ok {
		t.Fatalf("expected confirmed 0-pane draining roami-term to pass, got %q", reason)
	}

	// Process inside active agent pane scope MUST be rejected!
	inScope := liveOK
	inScope.PaneScope = "roami-native-pane-live.scope"
	if ok, _ := verifyOrphanBeforeKill(item, inScope, nil, 9999, 9998); ok {
		t.Fatal("expected active agent pane scope process to be rejected")
	}
}

func TestExecuteProcessActionProtectsSelfAndStartTimeMismatch(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only live /proc test")
	}
	// Self PID must always be rejected as protected.
	if _, err := executeProcessAction(os.Getpid(), "terminate", 0); err == nil {
		t.Fatal("expected executeProcessAction to refuse self PID")
	}
	// Mismatched startTime must be rejected before any action.
	if _, err := executeProcessAction(os.Getpid(), "renice", 1); err == nil {
		t.Fatal("expected executeProcessAction to refuse mismatched startTime")
	}
}

func TestAnalyzeTermHostsProtectsActiveTestHost(t *testing.T) {
	raws := []rawProcess{
		{PID: 1001, PPID: 1, Name: "roami-term", Cmdline: "/tmp/TestActive/roami-term", ExePath: "/tmp/TestActive/roami-term"},
		{PID: 1002, PPID: 1001, Name: "bash", Cmdline: "/bin/bash"}, // active pane child under test host 1001
		{PID: 1003, PPID: 1, Name: "roami-term", Cmdline: "/tmp/TestDead/roami-term", ExePath: "/tmp/TestDead/roami-term"},
	}
	hosts, zeroOrphans := analyzeTermHosts(raws)
	if len(hosts) != 2 {
		t.Fatalf("expected 2 term hosts, got %d", len(hosts))
	}
	if zeroOrphans[1001] {
		t.Fatal("active /tmp/Test* roami-term with live child pane must NOT be marked orphan")
	}
	if !zeroOrphans[1003] {
		t.Fatal("0-pane /tmp/Test* roami-term should be marked orphan")
	}
}

func TestValidateContainerNameAndDockerSize(t *testing.T) {
	if !validateContainerName("omniroute") || !validateContainerName("acp-tiles_1.0") {
		t.Fatal("valid container names rejected")
	}
	for _, bad := range []string{"", "-flag", "foo;rm -rf /", "a b", "../etc"} {
		if validateContainerName(bad) {
			t.Fatalf("invalid container name %q accepted", bad)
		}
	}
	if got := parseDockerSizeBytes("320MiB / 31GiB"); got != 320*1024*1024 {
		t.Fatalf("parseDockerSizeBytes = %d, want %d", got, 320*1024*1024)
	}
}
