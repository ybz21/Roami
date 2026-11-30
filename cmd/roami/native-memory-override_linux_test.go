package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/memguard"
)

func TestNativeCLIMemoryOverrideIsPerInvocation(t *testing.T) {
	if os.Getenv("ROAMI_NATIVE_MEMORY_SCOPE_TEST") != "1" {
		t.Skip("requires an isolated instance and Linux memory delegation")
	}
	root := os.Getenv("ROAMI_HOME")
	if root == "" || os.Getenv("TMUX_BIN") != filepath.Join(root, "tmux") {
		t.Fatal("requires isolated-roami.sh")
	}
	launcher := func(action string) {
		out, err := exec.Command("bash", "../../scripts/dev/isolated-roami.sh", root, action).CombinedOutput()
		if err != nil {
			t.Errorf("isolated instance %s: %v\n%s", action, err, out)
		}
	}
	launcher("--verify")
	if t.Failed() {
		t.FailNow()
	}
	t.Cleanup(func() { launcher("--stop") })
	termBin := filepath.Join(t.TempDir(), "roami-term")
	if out, err := exec.Command("go", "build", "-o", termBin, "../roami-term").CombinedOutput(); err != nil {
		t.Fatalf("build roami-term: %v\n%s", err, out)
	}
	t.Setenv("ROAMI_TERM_BIN", termBin)
	t.Setenv(memguard.EnvHigh, "")
	t.Setenv(memguard.EnvSwap, "")
	if err := os.WriteFile(filepath.Join(root, "env"), []byte(memguard.EnvMax+"=256M\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, override string
		want           int
	}{
		{name: "cold-off", override: "off"},
		{name: "warm-default", want: 256 << 20},
		{name: "warm-override", override: "384M", want: 384 << 20},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(memguard.EnvMax, test.override)
			receipt := filepath.Join(root, test.name+".pid")
			var out, errOut bytes.Buffer
			args := []string{"--backend", "native", "--detach", test.name, "--", "/bin/sh", "-c", `printf '%s\n' "$$" > "$1"; exec sleep 25`, test.name, receipt}
			if handled, code := dispatchNativeSessionCLI("new", args, bytes.NewReader(nil), &out, &errOut); !handled || code != 0 {
				t.Fatalf("create: handled=%v code=%d output=%s error=%s", handled, code, out.String(), errOut.String())
			}
			defer func() {
				_, _ = dispatchNativeSessionCLI("kill", []string{"--backend", "native", test.name}, bytes.NewReader(nil), &out, &errOut)
			}()
			var pid string
			for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				if raw, err := os.ReadFile(receipt); err == nil {
					pid = strings.TrimSpace(string(raw))
					if _, err := strconv.Atoi(pid); err == nil {
						break
					}
				}
			}
			raw, err := os.ReadFile(fmt.Sprintf("/proc/%s/cgroup", pid))
			if err != nil {
				t.Fatal(err)
			}
			group, _ := strings.CutPrefix(strings.TrimSpace(string(raw)), "0::")
			guarded := strings.HasPrefix(filepath.Base(group), "roami-native-pane-")
			if guarded != (test.want > 0) {
				t.Fatalf("guarded=%v for override %q, wanted limit %d", guarded, test.override, test.want)
			}
			if guarded {
				limit, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", group, "memory.max"))
				if err != nil || strings.TrimSpace(string(limit)) != strconv.Itoa(test.want) {
					t.Fatalf("memory.max=%q err=%v, want %d", limit, err, test.want)
				}
			}
			t.Logf("%s guarded=%v expected memory.max=%d", test.name, guarded, test.want)
		})
	}
}
