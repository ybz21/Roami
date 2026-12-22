package hostmonitor

import "testing"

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

func TestParseProcPIDStatWithParensAndCgroup(t *testing.T) {
	stat := "4242 (chrome (renderer)) S 1000 4242 1000 0 -1 4194304 100 0 0 0 120 30 0 0 20 10 1 0 99999 0 0\n"
	comm, ppid, utime, stime, nice, ok := parseProcPIDStat(stat)
	if !ok || comm != "chrome (renderer)" || ppid != 1000 || utime != 120 || stime != 30 || nice != 10 {
		t.Fatalf("parseProcPIDStat got comm=%q ppid=%d u=%d s=%d nice=%d ok=%v", comm, ppid, utime, stime, nice, ok)
	}

	cgPath, scope := parseCgroupScope("0::/user.slice/user-1000.slice/roami-native-pane-abc123.scope\n")
	if cgPath != "/user.slice/user-1000.slice/roami-native-pane-abc123.scope" || scope != "roami-native-pane-abc123.scope" {
		t.Fatalf("parseCgroupScope got %q / %q", cgPath, scope)
	}
}

func TestClassifyProcessProtectsBusinessSessionsAndCore(t *testing.T) {
	// 1. Live business Agent session in roami-native-pane scope MUST ALWAYS be protected,
	// even if its cmdline happens to reference /tmp/Test*!
	agentInScope := classifyProcess(rawProcess{
		PID:        5001,
		PPID:       2000,
		Name:       "claude",
		Cmdline:    "claude --cwd /tmp/TestSomething",
		CgroupPath: "/user.slice/roami-native-pane-live1.scope",
		PaneScope:  "roami-native-pane-live1.scope",
		RSSBytes:   500 << 20,
	}, 9999, 9998, nil)
	if !agentInScope.Protected || agentInScope.Orphan || agentInScope.Category != CatAgent {
		t.Fatalf("active agent session must be protected & not orphan: %+v", agentInScope)
	}

	// 2. PID 1 & systemd MUST be protected.
	initProc := classifyProcess(rawProcess{PID: 1, PPID: 0, Name: "systemd", Cmdline: "/sbin/init"}, 9999, 9998, nil)
	if !initProc.Protected {
		t.Fatalf("PID 1 must be protected: %+v", initProc)
	}

	// 3. Active roami-term host MUST be protected.
	activeTerm := classifyProcess(rawProcess{PID: 3001, PPID: 1, Name: "roami-term", Cmdline: "roami-term --socket /run/host-1.sock"}, 9999, 9998, map[int]bool{})
	if !activeTerm.Protected || activeTerm.Orphan || activeTerm.Category != CatTerm {
		t.Fatalf("active roami-term must be protected: %+v", activeTerm)
	}

	// 4. 0-pane draining roami-term IS classified as orphan and NOT protected.
	emptyTerm := classifyProcess(rawProcess{PID: 3002, PPID: 1, Name: "roami-term", Cmdline: "roami-term --socket /run/host-old.sock"}, 9999, 9998, map[int]bool{3002: true})
	if emptyTerm.Protected || !emptyTerm.Orphan || emptyTerm.Category != CatOrphan {
		t.Fatalf("0-pane draining roami-term should be orphan: %+v", emptyTerm)
	}

	// 5. /tmp/Test* orphan outside pane scope IS classified as orphan.
	testOrphan := classifyProcess(rawProcess{PID: 4001, PPID: 1, Name: "roami-term", Cmdline: "/tmp/TestNativeHost123/roami-term"}, 9999, 9998, nil)
	if testOrphan.Protected || !testOrphan.Orphan || testOrphan.Category != CatOrphan {
		t.Fatalf("test orphan should be cleanable: %+v", testOrphan)
	}

	// 6. Chrome renderer is classified as chrome and NOT protected.
	chromeProc := classifyProcess(rawProcess{PID: 6001, PPID: 6000, Name: "chrome", Cmdline: "/usr/bin/chrome --type=renderer"}, 9999, 9998, nil)
	if chromeProc.Protected || chromeProc.Category != CatChrome {
		t.Fatalf("chrome renderer classification wrong: %+v", chromeProc)
	}

	// 7. roami server core process MUST be protected.
	roamiServer := classifyProcess(rawProcess{PID: 7001, PPID: 1, Name: "roami", Cmdline: "/usr/local/bin/roami server --port 8080"}, 9999, 9998, nil)
	if !roamiServer.Protected {
		t.Fatalf("roami server must be protected: %+v", roamiServer)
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
