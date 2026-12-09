package agentlifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed pi_lifecycle_extension.js
var piLifecycleExtensionTemplate string

const piCallbackPlaceholder = "__ROAMI_PI_CALLBACK_ARGV__"

var piSemverPattern = regexp.MustCompile(`(?:^|\s)v?([0-9]+)\.([0-9]+)(?:\.([0-9]+))?(?:[-+][^\s]*)?(?:\s|$)`)

func init() {
	mustRegisterInteractivePreparer(piInteractivePreparer{})
}

type piInteractivePreparer struct{}

func (piInteractivePreparer) Kind() string { return "pi" }

func (piInteractivePreparer) PrepareInteractive(ctx context.Context, options SessionOptions) ([]string, error) {
	return PreparePi(ctx, options)
}

func (piInteractivePreparer) ResumeArgs(conversation string) ([]string, bool) {
	return []string{"--session", conversation}, true
}

// PiHookConfiguration describes the read-only callback contract used by the Pi lifecycle extension.
func PiHookConfiguration(executable string) (map[string]any, error) {
	executable = stableHookExecutable(executable)
	return map[string]any{
		"executor": "pi",
		"flag":     "--extension",
		"command":  []string{executable, "agent", "execution", "event", "--executor", "pi", "--file", "-"},
		"events": []string{
			"session_start",
			"input",
			"before_agent_start",
			"tool_call",
			"tool_execution_end",
			"message_end",
			"turn_end",
			"agent_settled",
			"session_shutdown",
		},
	}, nil
}

// PreparePi installs a scoped, instance-local Pi lifecycle extension without touching ~/.pi config.
func PreparePi(ctx context.Context, options SessionOptions) ([]string, error) {
	for _, path := range []string{options.Executable, options.Directory, options.DataDir} {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("INVALID_PI_LIFECYCLE_PATH")
		}
	}
	for _, path := range []string{options.HomeDir, options.DatabaseDir, options.BackupDir} {
		if path != "" && !filepath.IsAbs(path) {
			return nil, fmt.Errorf("INVALID_PI_LIFECYCLE_PATH")
		}
	}
	probeContext, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(probeContext, options.Binary, "--help")
	command.Dir = options.Directory
	output := &boundedOutput{limit: 256_000}
	command.Stdout, command.Stderr, command.WaitDelay = output, io.Discard, time.Second
	if command.Run() != nil || !bytes.Contains(output.data, []byte("--extension")) || !bytes.Contains(output.data, []byte("--session-dir")) {
		return nil, fmt.Errorf("PI_LIFECYCLE_UNAVAILABLE")
	}
	if !piVersionSupported(probeContext, options.Binary, options.Directory) {
		return nil, fmt.Errorf("PI_LIFECYCLE_UNAVAILABLE")
	}

	options.Executable = stableHookExecutable(options.Executable)
	argv := append(callbackArguments(options, "pi", "event"), "--file", "-")
	extensionPath, err := storePiExtension(options.DataDir, argv)
	if err != nil {
		return nil, err
	}
	sessionDir, err := piSessionDirectory(options.Directory)
	if err != nil {
		return nil, err
	}
	return []string{"--extension", extensionPath, "--session-dir", sessionDir}, nil
}

func piExtensionsDirectory(dataDir string) string {
	return filepath.Join(dataDir, "agents", "pi-extensions")
}

func renderPiExtension(argv []string) ([]byte, error) {
	if len(argv) == 0 || len(argv) > 64 || strings.TrimSpace(argv[0]) == "" {
		return nil, fmt.Errorf("INVALID_PI_LIFECYCLE_EXTENSION")
	}
	for _, arg := range argv {
		if len(arg) > 8192 || strings.ContainsRune(arg, 0) {
			return nil, fmt.Errorf("INVALID_PI_LIFECYCLE_EXTENSION")
		}
	}
	if !strings.Contains(piLifecycleExtensionTemplate, piCallbackPlaceholder) {
		return nil, fmt.Errorf("INVALID_PI_LIFECYCLE_EXTENSION")
	}
	encodedArgv, err := json.Marshal(argv)
	if err != nil {
		return nil, fmt.Errorf("INVALID_PI_LIFECYCLE_EXTENSION")
	}
	rendered := strings.Replace(piLifecycleExtensionTemplate, piCallbackPlaceholder, string(encodedArgv), 1)
	return []byte(rendered), nil
}

func storePiExtension(dataDir string, argv []string) (string, error) {
	data, err := renderPiExtension(argv)
	if err != nil {
		return "", err
	}
	directory := piExtensionsDirectory(dataDir)
	if err = os.MkdirAll(directory, 0700); err != nil {
		return "", fmt.Errorf("PI_EXTENSION_STORAGE_UNAVAILABLE")
	}
	digest := sha256.Sum256(data)
	path := filepath.Join(directory, hex.EncodeToString(digest[:])+".js")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() > 128_000 {
			return "", fmt.Errorf("PI_EXTENSION_STORAGE_CONFLICT")
		}
		stored, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(stored, data) {
			return "", fmt.Errorf("PI_EXTENSION_STORAGE_CONFLICT")
		}
		return path, nil
	}
	temporary, err := os.CreateTemp(directory, ".pi-lifecycle-*.js")
	if err != nil {
		return "", fmt.Errorf("PI_EXTENSION_STORAGE_UNAVAILABLE")
	}
	defer os.Remove(temporary.Name())
	if err = temporary.Chmod(0600); err != nil {
		temporary.Close()
		return "", fmt.Errorf("PI_EXTENSION_STORAGE_UNAVAILABLE")
	}
	if _, err = temporary.Write(data); err == nil {
		err = temporary.Sync()
	}
	closed := temporary.Close()
	if err == nil {
		err = closed
	}
	if err != nil || os.Rename(temporary.Name(), path) != nil {
		return "", fmt.Errorf("PI_EXTENSION_STORAGE_UNAVAILABLE")
	}
	root, err := os.Open(directory)
	if err != nil {
		return "", fmt.Errorf("PI_EXTENSION_STORAGE_UNAVAILABLE")
	}
	defer root.Close()
	if root.Sync() != nil {
		return "", fmt.Errorf("PI_EXTENSION_STORAGE_UNAVAILABLE")
	}
	return path, nil
}

func piSessionDirectory(directory string) (string, error) {
	piHome := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR"))
	if piHome == "" {
		userHome, err := os.UserHomeDir()
		if err != nil || !filepath.IsAbs(userHome) {
			return "", fmt.Errorf("INVALID_PI_LIFECYCLE_PATH")
		}
		piHome = filepath.Join(userHome, ".pi", "agent")
	}
	if !filepath.IsAbs(piHome) {
		return "", fmt.Errorf("INVALID_PI_LIFECYCLE_PATH")
	}
	canonicalDir := filepath.Clean(directory)
	if resolved, err := filepath.EvalSymlinks(directory); err == nil {
		canonicalDir = filepath.Clean(resolved)
	}
	trimmed := strings.TrimLeft(canonicalDir, "/\\")
	encoded := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(trimmed)
	return filepath.Join(filepath.Clean(piHome), "sessions", "--"+encoded+"--"), nil
}

// Pi 1.1.0 introduced agent_settled.aborted; reject older binaries so runs cannot settle ambiguously.
func piVersionSupported(ctx context.Context, binary, directory string) bool {
	versionCmd := exec.CommandContext(ctx, binary, "--version")
	versionCmd.Dir = directory
	output := &boundedOutput{limit: 16_384}
	versionCmd.Stdout, versionCmd.Stderr, versionCmd.WaitDelay = output, io.Discard, time.Second
	if versionCmd.Run() != nil {
		return false
	}
	return piVersionAtLeast(string(output.data), 1, 1)
}

func piVersionAtLeast(raw string, minMajor, minMinor int) bool {
	match := piSemverPattern.FindStringSubmatch(strings.TrimSpace(raw))
	if len(match) < 3 {
		return false
	}
	major, errMajor := strconv.Atoi(match[1])
	minor, errMinor := strconv.Atoi(match[2])
	if errMajor != nil || errMinor != nil {
		return false
	}
	return major > minMajor || (major == minMajor && minor >= minMinor)
}
