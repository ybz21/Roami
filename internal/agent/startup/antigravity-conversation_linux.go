//go:build linux

package agentstartup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/terminal"
	"golang.org/x/sys/unix"
)

type antigravityConversationLog struct {
	pipe   *os.File
	keeper *os.File
	binary os.FileInfo
	path   string
	done   chan struct{}
}

func openAntigravityConversationLog(ctx context.Context, path, binary string, args []string) *antigravityConversationLog {
	if !validAntigravityAttemptName(filepath.Base(path)) || !privateAntigravityPath(filepath.Dir(path), true) {
		return nil
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if flag := strings.TrimLeft(arg, "-"); strings.HasPrefix(arg, "-") && (flag == "log-file" || strings.HasPrefix(flag, "log-file=")) {
			return nil
		}
	}
	// Run the version probe only for the vendor executable, leaving shell wrappers in control.
	f, err := os.Open(binary)
	if err != nil {
		return nil
	}
	binaryInfo, statErr := f.Stat()
	var magic [4]byte
	_, err = io.ReadFull(f, magic[:])
	_ = f.Close()
	if statErr != nil || err != nil || string(magic[:]) != "\x7fELF" {
		return nil
	}
	check, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	version, err := exec.CommandContext(check, binary, "--version").Output()
	if err != nil || !antigravityVersionSupportsLogFile(string(version)) {
		return nil
	}
	helpOut, helpErr := exec.CommandContext(check, binary, "--help").CombinedOutput()
	if helpErr != nil || !bytes.Contains(helpOut, []byte("--log-file")) {
		return nil
	}
	current, err := os.Stat(binary)
	if err != nil || !os.SameFile(binaryInfo, current) {
		return nil
	}
	fifo := path + antigravityLogSuffix
	if err := unix.Mkfifo(fifo, 0600); err != nil {
		return nil
	}
	pipe, err := os.OpenFile(fifo, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		_ = os.Remove(fifo)
		return nil
	}
	keeper, err := os.OpenFile(fifo, os.O_WRONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		_ = pipe.Close()
		_ = os.Remove(fifo)
		return nil
	}
	return &antigravityConversationLog{pipe: pipe, keeper: keeper, binary: binaryInfo, path: path, done: make(chan struct{})}
}

func (l *antigravityConversationLog) args(args []string) []string {
	if l == nil {
		return args
	}
	return append([]string{"--log-file", l.path + antigravityLogSuffix}, args...)
}

func (l *antigravityConversationLog) monitor(pid int) {
	if l == nil {
		return
	}
	inspector := terminal.UnixBackend{}
	identity, err := inspector.ProcessIdentity(pid)
	observer, observerErr := inspector.ProcessIdentity(os.Getpid())
	home, homeErr := agent.AntigravityUserHomeDir()
	// Agy can replace its executable between the version probe and launch.
	binary, binaryErr := os.Stat(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	if err != nil || observerErr != nil || homeErr != nil || !filepath.IsAbs(home) || binaryErr != nil || !os.SameFile(l.binary, binary) {
		close(l.done)
		// Keep draining the vendor pipe so loss of metadata cannot stall the CLI.
		go io.Copy(io.Discard, l.pipe)
		return
	}
	go func() {
		defer close(l.done)
		binding := AntigravityConversation{Process: identity, Observer: observer, Home: home}
		path := l.path + antigravityBindingSuffix
		if writeAntigravityConversation(path, binding) == nil {
			observeAntigravityStream(bufio.NewScanner(l.pipe), func() { _ = l.keeper.Close() }, func(id string) bool {
				binding.ID = id
				binding.Generation++
				return writeAntigravityConversation(path, binding) == nil
			})
		}
		_ = os.Remove(path)
		_, _ = io.Copy(io.Discard, l.pipe)
	}()
}

func (l *antigravityConversationLog) close(started bool) {
	if l == nil {
		return
	}
	_ = l.keeper.Close()
	_ = l.pipe.Close()
	if started {
		<-l.done
	}
	_ = os.Remove(l.path + antigravityLogSuffix)
	_ = os.Remove(l.path + antigravityBindingSuffix)
}

func privateAntigravityPath(path string, directory bool) bool {
	st, err := os.Lstat(path)
	if err != nil || st.Mode().Perm()&0077 != 0 {
		return false
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == uint32(os.Geteuid()) && (directory && st.IsDir() || !directory && st.Mode().IsRegular())
}

func antigravityObserver(procDir string) string {
	stat, err := os.ReadFile(filepath.Join(procDir, "stat"))
	end := bytes.LastIndexByte(stat, ')')
	if err != nil || end < 0 {
		return ""
	}
	fields := bytes.Fields(stat[end+1:])
	if len(fields) < 2 {
		return ""
	}
	parent, err := strconv.Atoi(string(fields[1]))
	if err != nil || parent <= 1 {
		return ""
	}
	identity, _ := (terminal.UnixBackend{}).ProcessIdentity(parent)
	return identity
}

func ownsAntigravityProcess(procDir string) bool {
	st, err := os.Stat(procDir)
	if err != nil {
		return false
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == uint32(os.Geteuid())
}

// FindAntigravityConversation walks the selected pane's children, including
// children spawned by other threads. Ambiguous panes have no rendered binding.
func FindAntigravityConversation(lockDir string, panePID int) (AntigravityConversation, bool) {
	if panePID <= 0 || lockDir == "" {
		return AntigravityConversation{}, false
	}
	pids := []int{panePID}
	seen := map[int]bool{panePID: true}
	found := 0
	for i := 0; i < len(pids); i++ {
		pid := pids[i]
		procDir := filepath.Join("/proc", strconv.Itoa(pid))
		if !ownsAntigravityProcess(procDir) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procDir, "stat"))
		end := bytes.LastIndexByte(raw, ')')
		if err != nil || end+2 >= len(raw) || end < 0 {
			continue
		}
		switch raw[end+2] {
		case 'T', 't', 'Z', 'X':
			continue
		}
		args, _ := os.ReadFile(filepath.Join(procDir, "cmdline"))
		if cmd, _, ok := bytes.Cut(args, []byte{0}); ok && filepath.Base(string(cmd)) == "agy" {
			if found != 0 {
				return AntigravityConversation{}, false
			}
			found = pid
			continue
		}
		taskDir := filepath.Join(procDir, "task")
		threads, _ := os.ReadDir(taskDir)
		for _, thread := range threads {
			children, _ := os.ReadFile(filepath.Join(taskDir, thread.Name(), "children"))
			for _, child := range bytes.Fields(children) {
				childPID, err := strconv.Atoi(string(child))
				if err != nil || childPID <= 0 || seen[childPID] {
					continue
				}
				if len(pids) == 128 {
					return AntigravityConversation{}, false
				}
				seen[childPID] = true
				pids = append(pids, childPID)
			}
		}
	}
	return readAntigravityConversation(lockDir, found)
}

// The provider's arguments and logs are never exposed.
func readAntigravityConversation(lockDir string, pid int) (AntigravityConversation, bool) {
	if pid <= 0 || lockDir == "" {
		return AntigravityConversation{}, false
	}
	inspector := terminal.UnixBackend{}
	token, err := inspector.ProcessIdentity(pid)
	if err != nil {
		return AntigravityConversation{}, false
	}
	procDir := filepath.Join("/proc", strconv.Itoa(pid))
	if !ownsAntigravityProcess(procDir) {
		return AntigravityConversation{}, false
	}
	argv, err := os.ReadFile(filepath.Join(procDir, "cmdline"))
	args := bytes.SplitN(argv, []byte{0}, 4)
	if err != nil || len(args) != 4 || filepath.Base(string(args[0])) != "agy" || string(args[1]) != "--log-file" {
		return AntigravityConversation{}, false
	}
	fifo := string(args[2])
	dir := filepath.Join(lockDir, "antigravity")
	base, ok := strings.CutSuffix(filepath.Base(fifo), antigravityLogSuffix)
	if !ok || !validAntigravityAttemptName(base) || filepath.Dir(fifo) != dir || !privateAntigravityPath(dir, true) {
		return AntigravityConversation{}, false
	}
	path := filepath.Join(dir, base+antigravityBindingSuffix)
	if !privateAntigravityPath(path, false) {
		return AntigravityConversation{}, false
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return AntigravityConversation{}, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	_ = f.Close()
	var binding AntigravityConversation
	home, homeErr := agent.AntigravityUserHomeDir()
	current, currentErr := inspector.ProcessIdentity(pid)
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &binding) != nil ||
		binding.Process != token || currentErr != nil || current != token || homeErr != nil || binding.Home != home ||
		binding.Observer == "" || binding.Observer != antigravityObserver(procDir) ||
		(binding.ID != "" && !agent.ValidAntigravityConversationID(binding.ID)) {
		return AntigravityConversation{}, false
	}
	return binding, true
}

// OpenAntigravityTranscript walks the fixed vendor layout by descriptor.
// A symlink can never substitute a conversation or another user's file.
func OpenAntigravityTranscript(binding AntigravityConversation) (*AntigravityTranscriptFile, error) {
	if !agent.ValidAntigravityConversationID(binding.ID) || !filepath.IsAbs(binding.Home) {
		return nil, os.ErrInvalid
	}
	parts := []string{".gemini", "antigravity-cli", "brain", binding.ID, ".system_generated", "logs"}
	return openAntigravityTranscriptWalk(binding.Home, parts)
}

// OpenAntigravityTranscriptInProviderHome opens transcript.jsonl rooted at a canonical
// ProviderHome (<home>/.gemini/antigravity-cli), enforcing owner, O_NOFOLLOW, 0022, and Nlink == 1
// at every directory level and on the opened transcript descriptor.
func OpenAntigravityTranscriptInProviderHome(providerHome, conversationID string) (*AntigravityTranscriptFile, error) {
	if !agent.ValidAntigravityConversationID(conversationID) || !filepath.IsAbs(providerHome) {
		return nil, os.ErrInvalid
	}
	resolved, err := filepath.EvalSymlinks(providerHome)
	if err != nil || resolved != filepath.Clean(providerHome) {
		return nil, os.ErrPermission
	}
	if filepath.Base(resolved) == "antigravity-cli" && filepath.Base(filepath.Dir(resolved)) == ".gemini" {
		userHome := filepath.Dir(filepath.Dir(resolved))
		return openAntigravityTranscriptWalk(userHome, []string{".gemini", "antigravity-cli", "brain", conversationID, ".system_generated", "logs"})
	}
	return openAntigravityTranscriptWalk(resolved, []string{"brain", conversationID, ".system_generated", "logs"})
}

func openAntigravityTranscriptWalk(root string, parts []string) (*AntigravityTranscriptFile, error) {
	dir, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	for i := 0; ; i++ {
		var st unix.Stat_t
		if unix.Fstat(dir, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 {
			_ = unix.Close(dir)
			return nil, os.ErrPermission
		}
		if i == len(parts) {
			break
		}
		part := parts[i]
		next, err := unix.Openat(dir, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(dir)
		if err != nil {
			return nil, err
		}
		dir = next
	}
	defer unix.Close(dir)
	fd, err := unix.Openat(dir, "transcript.jsonl", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 || st.Nlink != 1 {
		_ = unix.Close(fd)
		return nil, os.ErrPermission
	}
	return &AntigravityTranscriptFile{File: os.NewFile(uintptr(fd), "antigravity-transcript"), Device: uint64(st.Dev), Inode: uint64(st.Ino)}, nil
}
