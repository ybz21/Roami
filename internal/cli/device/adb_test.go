package device

import "testing"

func TestMatchDeviceAliasesAndIndexes(t *testing.T) {
	raw := `List of devices attached
emulator-5554          device product:sdk_gphone64_x86_64 model:Pixel_8_Pro device:emu64x
adb-R5CW21K89AB-x9Kp._adb-tls-connect._tcp device product:e1q model:Galaxy_S24 device:e1q
`
	devs := parseADBDevices(raw)
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(devs))
	}
	if devs[0].Alias != "emu1" {
		t.Fatalf("expected emu1, got %q", devs[0].Alias)
	}
	if devs[1].Alias != "galaxys24" {
		t.Fatalf("expected galaxys24, got %q", devs[1].Alias)
	}
	if d, ok := matchDevice(devs, "1"); !ok || d.Serial != "emulator-5554" {
		t.Fatalf("index 1 failed: %+v %v", d, ok)
	}
	if d, ok := matchDevice(devs, "2"); !ok || d.Serial != devs[1].Serial {
		t.Fatalf("index 2 failed: %+v %v", d, ok)
	}
	if d, ok := matchDevice(devs, "galaxys24"); !ok || d.Serial != devs[1].Serial {
		t.Fatalf("alias match failed: %+v %v", d, ok)
	}
	if d, ok := matchDevice(devs, "adb-R5CW"); !ok || d.Serial != devs[1].Serial {
		t.Fatalf("prefix match failed: %+v %v", d, ok)
	}
}

func TestClassifyADBActionRedactsTextAndSkipsProbes(t *testing.T) {
	if _, ok := classifyADBAction([]string{"devices", "-l"}); ok {
		t.Fatal("devices probe must not trigger activity")
	}
	if act, ok := classifyADBAction([]string{"-s", "emu1", "shell", "input", "tap", "540", "1680"}); !ok || act != "tap (540, 1680)" {
		t.Fatalf("unexpected tap: %q %v", act, ok)
	}
	if act, ok := classifyADBAction([]string{"shell", "input", "text", "secret123"}); !ok || act != "input text (len=9)" {
		t.Fatalf("input text must be redacted, got %q %v", act, ok)
	}
	if act, ok := classifyADBAction([]string{"exec-out", "screencap", "-p"}); !ok || act != "screencap" {
		t.Fatalf("expected screencap, got %q %v", act, ok)
	}
}

func TestGlobalFlagScanningAndExplicitTargetSelectors(t *testing.T) {
	devs := []adbDevice{
		{Serial: "emulator-5554", Model: "Pixel 8 Pro", Alias: "emu1", State: "device"},
		{Serial: "R5CW21K89AB", Model: "Galaxy S24", Alias: "galaxys24", State: "device"},
	}

	// -H host -P 5037 -s emu1 must still locate and translate -s emu1.
	got, serial, alias, _ := resolveADBArgsWithDevices(
		[]string{"-H", "127.0.0.1", "-P", "5037", "-s", "emu1", "shell", "input", "tap", "10", "20"},
		"session-a", "", func() []adbDevice { return devs },
	)
	if serial != "emulator-5554" || alias != "emu1" || got[5] != "emulator-5554" {
		t.Fatalf("expected translated -s emulator-5554, got args=%v serial=%q alias=%q", got, serial, alias)
	}

	// Explicit -d / -e / -t must NOT inject a conflicting -s.
	for _, flagArgs := range [][]string{
		{"-d", "shell", "input", "tap", "10", "20"},
		{"-e", "shell", "input", "tap", "10", "20"},
		{"-t", "1", "shell", "input", "tap", "10", "20"},
	} {
		forwarded, _, _, _ := resolveADBArgsWithDevices(flagArgs, "session-a", t.TempDir(), func() []adbDevice { return devs })
		if forwarded[0] == "-s" {
			t.Fatalf("must not inject -s when explicit selector is present: %v -> %v", flagArgs, forwarded)
		}
	}
}

func TestSessionFromWorktreeCwd(t *testing.T) {
	if got := sessionFromWorktreeCwd("/home/ai/codes/ttmux/.worktrees/2026-1223-1704-xgc3"); got != "2026-1223-1704-xgc3" {
		t.Fatalf("expected 2026-1223-1704-xgc3, got %q", got)
	}
	if got := sessionFromWorktreeCwd("/home/ai/codes/ttmux/.worktrees/2026-1223-1704-xgc3/frontend"); got != "2026-1223-1704-xgc3" {
		t.Fatalf("expected 2026-1223-1704-xgc3 from subdir, got %q", got)
	}
	if got := sessionFromWorktreeCwd("/home/ai/codes/ttmux"); got != "" {
		t.Fatalf("expected empty for non-worktree dir, got %q", got)
	}
}
