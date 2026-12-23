package device

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/deviceactivity"
	"github.com/ybz21/Roami/internal/storage"
)

type adbDevice struct {
	Serial string
	Model  string
	Alias  string
	State  string
}

func Run(args []string) int {
	if len(args) == 0 {
		args = []string{"help"}
	}
	const bin = "adb"

	sessionID := resolveSessionID()
	dataDir := resolveDataDir()

	// Resolve short alias / numeric index after -s and infer target serial without adding any new CLI flags.
	forwarded, targetSerial, targetAlias, targetModel := resolveADBArgs(args, sessionID, dataDir)
	action, track := classifyADBAction(forwarded)
	opID := newOperationID()

	if track && dataDir != "" && targetSerial != "" {
		_, _ = deviceactivity.Apply(dataDir, deviceactivity.Event{
			SessionID:    sessionID,
			DeviceKind:   deviceactivity.DevicePhone,
			ResourceID:   targetSerial,
			ResourceName: targetModel,
			Alias:        targetAlias,
			Action:       action,
			OperationID:  opID,
			InFlight:     true,
			EventType:    "operation_start",
		})
	}

	cmd := exec.Command(bin, forwarded...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()

	if track && dataDir != "" && targetSerial != "" {
		_, _ = deviceactivity.Apply(dataDir, deviceactivity.Event{
			SessionID:    sessionID,
			DeviceKind:   deviceactivity.DevicePhone,
			ResourceID:   targetSerial,
			ResourceName: targetModel,
			Alias:        targetAlias,
			Action:       action,
			OperationID:  opID,
			InFlight:     false,
			EventType:    "operation_finish",
		})
	}

	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		fmt.Fprintf(os.Stderr, "调用 %s 失败: %v\n", bin, err)
		return 1
	}
	return 0
}

var worktreeSessionRe = regexp.MustCompile(`(?:^|/)\.worktrees/(\d{4}-\d{4}-\d{4}-[a-z0-9]{4})(?:/|$)`)

func sessionFromWorktreeCwd(cwd string) string {
	if m := worktreeSessionRe.FindStringSubmatch(cwd); len(m) == 2 {
		return m[1]
	}
	return ""
}

func resolveSessionID() string {
	if cwd, err := os.Getwd(); err == nil {
		if s := sessionFromWorktreeCwd(cwd); s != "" {
			return s
		}
	}
	if s := deviceactivity.NormalizeSessionID(os.Getenv("ROAMI_SESSION")); s != "" {
		return s
	}
	return deviceactivity.NormalizeSessionID(os.Getenv("ROAMI_CONVERSATION_ID"))
}

func resolveDataDir() string {
	paths, err := storage.ResolvePaths("", "")
	if err != nil {
		return ""
	}
	return paths.Data
}

func newOperationID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "adb-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("adb-%d", os.Getpid())
}

// resolveADBArgs resolves short aliases / 1-based indexes / unique prefixes passed to -s
// into real adb serials, and infers target metadata when -s is omitted.
func resolveADBArgs(args []string, sessionID, dataDir string) ([]string, string, string, string) {
	return resolveADBArgsWithDevices(args, sessionID, dataDir, listADBDevices)
}

func resolveADBArgsWithDevices(args []string, sessionID, dataDir string, getDevices func() []adbDevice) ([]string, string, string, string) {
	out := append([]string(nil), args...)
	sIdx, hasExplicitTarget := scanADBGlobalFlags(out)

	// Fast path when -s is absent.
	if sIdx < 0 {
		if hasExplicitTarget {
			// Respect explicit -d / -e / -t without injecting a conflicting -s.
			return out, "", "", ""
		}
		if _, track := classifyADBAction(out); !track {
			return out, "", "", ""
		}
		devs := getDevices()
		if envSerial := strings.TrimSpace(os.Getenv("ANDROID_SERIAL")); envSerial != "" {
			if d, ok := matchDevice(devs, envSerial); ok {
				return out, d.Serial, d.Alias, d.Model
			}
			return out, envSerial, shortAliasFor(envSerial, ""), ""
		}
		if d, ok := soleReadyDevice(devs); ok {
			return out, d.Serial, d.Alias, d.Model
		}
		// Sticky fallback: reuse last phone operated by this session when multiple devices exist.
		if prev := deviceactivity.LastSessionResource(dataDir, sessionID, deviceactivity.DevicePhone); prev != "" {
			if d, ok := matchDevice(devs, prev); ok && d.State == "device" {
				return append([]string{"-s", d.Serial}, out...), d.Serial, d.Alias, d.Model
			}
		}
		return out, "", "", ""
	}

	rawTarget := out[sIdx+1]
	devs := getDevices()
	if d, ok := matchDevice(devs, rawTarget); ok {
		out[sIdx+1] = d.Serial
		return out, d.Serial, d.Alias, d.Model
	}
	return out, rawTarget, shortAliasFor(rawTarget, ""), ""
}

// scanADBGlobalFlags scans leading adb global flags before the subcommand, properly
// skipping value-taking flags (-s, -t, -H, -P, -L) and detecting explicit device selectors (-s/-d/-e/-t).
func scanADBGlobalFlags(args []string) (serialIdx int, hasExplicitTarget bool) {
	serialIdx = -1
	for i := 0; i < len(args); {
		a := args[i]
		if a == "-s" {
			hasExplicitTarget = true
			if i+1 < len(args) {
				serialIdx = i
			}
			i += 2
			continue
		}
		if a == "-t" {
			hasExplicitTarget = true
			i += 2
			continue
		}
		if a == "-H" || a == "-P" || a == "-L" {
			i += 2
			continue
		}
		if a == "-d" || a == "-e" {
			hasExplicitTarget = true
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	return serialIdx, hasExplicitTarget
}

func listADBDevices() []adbDevice {
	raw, err := exec.Command("adb", "devices", "-l").Output()
	if err != nil {
		return nil
	}
	return parseADBDevices(string(raw))
}

func parseADBDevices(out string) []adbDevice {
	var list []adbDevice
	emuCount := 0
	usedAlias := map[string]int{}
	for _, ln := range strings.Split(out, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "List of") || strings.HasPrefix(ln, "*") {
			continue
		}
		f := strings.Fields(ln)
		if len(f) < 2 {
			continue
		}
		d := adbDevice{Serial: f[0], Model: f[0], State: f[1]}
		for _, x := range f[2:] {
			if strings.HasPrefix(x, "model:") {
				d.Model = strings.ReplaceAll(strings.TrimPrefix(x, "model:"), "_", " ")
			}
		}
		base := shortAliasFor(d.Serial, d.Model)
		if strings.HasPrefix(d.Serial, "emulator-") {
			emuCount++
			base = fmt.Sprintf("emu%d", emuCount)
		}
		usedAlias[base]++
		if usedAlias[base] > 1 {
			d.Alias = fmt.Sprintf("%s-%d", base, usedAlias[base])
		} else {
			d.Alias = base
		}
		list = append(list, d)
	}
	return list
}

func shortAliasFor(serial, model string) string {
	if strings.HasPrefix(serial, "emulator-") {
		return "emu1"
	}
	s := strings.ToLower(strings.TrimSpace(model))
	if s != "" && s != strings.ToLower(serial) {
		var b strings.Builder
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				b.WriteRune(r)
				if b.Len() >= 10 {
					break
				}
			}
		}
		if b.Len() >= 2 {
			return b.String()
		}
	}
	if len(serial) <= 8 {
		return strings.ToLower(serial)
	}
	return strings.ToLower(serial[:6])
}

func soleReadyDevice(devs []adbDevice) (adbDevice, bool) {
	var found adbDevice
	count := 0
	for _, d := range devs {
		if d.State == "device" {
			found = d
			count++
		}
	}
	return found, count == 1
}

// matchDevice matches exact serial, 1-based ready index ("1", "2"), short alias ("emu1", "s24"),
// or a unique case-insensitive prefix.
func matchDevice(devs []adbDevice, query string) (adbDevice, bool) {
	q := strings.TrimSpace(query)
	if q == "" {
		return adbDevice{}, false
	}
	for _, d := range devs {
		if d.Serial == q {
			return d, true
		}
	}
	if idx, err := strconv.Atoi(q); err == nil && idx >= 1 {
		ready := make([]adbDevice, 0, len(devs))
		for _, d := range devs {
			if d.State == "device" {
				ready = append(ready, d)
			}
		}
		if idx <= len(ready) {
			return ready[idx-1], true
		}
	}
	ql := strings.ToLower(q)
	for _, d := range devs {
		if strings.ToLower(d.Alias) == ql {
			return d, true
		}
	}
	var match adbDevice
	hits := 0
	for _, d := range devs {
		if strings.HasPrefix(strings.ToLower(d.Serial), ql) || strings.HasPrefix(strings.ToLower(d.Alias), ql) {
			match = d
			hits++
		}
	}
	return match, hits == 1
}

// classifyADBAction distinguishes UI/device actions from probe/metadata commands
// and redacts sensitive input text values.
func classifyADBAction(args []string) (string, bool) {
	// Skip leading global flags like -s SERIAL, -d, -e.
	i := 0
	for i < len(args) {
		if args[i] == "-s" || args[i] == "-t" || args[i] == "-H" || args[i] == "-P" || args[i] == "-L" {
			i += 2
			continue
		}
		if strings.HasPrefix(args[i], "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return "", false
	}
	sub := args[i]
	rest := args[i+1:]
	switch sub {
	case "install", "install-multiple", "uninstall":
		return sub, true
	case "exec-out":
		if len(rest) > 0 && rest[0] == "screencap" {
			return "screencap", true
		}
		return "", false
	case "shell":
		if len(rest) == 0 {
			return "", false
		}
		if rest[0] == "input" && len(rest) >= 2 {
			switch rest[1] {
			case "tap":
				if len(rest) >= 4 {
					return fmt.Sprintf("tap (%s, %s)", rest[2], rest[3]), true
				}
				return "tap", true
			case "swipe":
				return "swipe", true
			case "keyevent":
				if len(rest) >= 3 {
					return "key " + rest[2], true
				}
				return "keyevent", true
			case "text":
				n := 0
				if len(rest) >= 3 {
					n = len(rest[2])
				}
				return fmt.Sprintf("input text (len=%d)", n), true
			default:
				return "input " + rest[1], true
			}
		}
		if rest[0] == "am" && len(rest) >= 2 && (rest[1] == "start" || rest[1] == "force-stop") {
			return "am " + rest[1], true
		}
		if rest[0] == "monkey" || rest[0] == "uiautomator" || rest[0] == "screencap" {
			return rest[0], true
		}
		return "", false
	default:
		return "", false
	}
}
