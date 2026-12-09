//go:build linux

package agentstartup

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/terminal"
	"golang.org/x/sys/unix"
)

type antigravityProcessRef struct {
	pid          int
	identity     string
	panePID      int
	paneIdentity string
	pidfd        int
}

func (r *antigravityProcessRef) close() {
	if r.pidfd >= 0 {
		_ = unix.Close(r.pidfd)
		r.pidfd = -1
	}
}

type antigravityProcFS struct {
	processIdentity func(pid int) (string, error)
	pidfdOpen       func(pid int) (int, error)
	pidfdAlive      func(fd int) bool
	ownsProc        func(procDir string) (bool, error)
	readFile        func(path string) ([]byte, error)
	readDir         func(path string) ([]os.DirEntry, error)
	readlink        func(path string) (string, error)
	openSafeDir     func(home string, parts ...string) (int, error)
	statSafeFile    func(dirFD int, name string) (unix.Stat_t, error)
	userHomeDir     func() (string, error)
	readRelay       func(lockDir string, proc antigravityProcessRef) (AntigravityConversation, bool)
}

func defaultAntigravityProcFS() antigravityProcFS {
	inspector := terminal.UnixBackend{}
	return antigravityProcFS{
		processIdentity: inspector.ProcessIdentity,
		pidfdOpen: func(pid int) (int, error) {
			return unix.PidfdOpen(pid, 0)
		},
		pidfdAlive: func(fd int) bool {
			return unix.PidfdSendSignal(fd, 0, nil, 0) == nil
		},
		ownsProc: func(procDir string) (bool, error) {
			st, err := os.Stat(procDir)
			if err != nil {
				return false, err
			}
			owner, ok := st.Sys().(*syscall.Stat_t)
			if !ok {
				return false, os.ErrInvalid
			}
			return owner.Uid == uint32(os.Geteuid()), nil
		},
		readFile:     os.ReadFile,
		readDir:      os.ReadDir,
		readlink:     os.Readlink,
		openSafeDir:  openSafeAntigravityDir,
		statSafeFile: statSafeAntigravityRegularFile,
		userHomeDir:  agent.AntigravityUserHomeDir,
		readRelay:    readAntigravityConversationForRef,
	}
}

func openSafeAntigravityDir(home string, parts ...string) (int, error) {
	if !filepath.IsAbs(home) {
		return -1, os.ErrInvalid
	}
	dir, err := unix.Open(home, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for i := 0; ; i++ {
		var st unix.Stat_t
		if unix.Fstat(dir, &st) != nil || st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 {
			_ = unix.Close(dir)
			return -1, os.ErrPermission
		}
		if i == len(parts) {
			return dir, nil
		}
		next, err := unix.Openat(dir, parts[i], unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		_ = unix.Close(dir)
		if err != nil {
			return -1, err
		}
		dir = next
	}
}

func statSafeAntigravityRegularFile(dirFD int, name string) (unix.Stat_t, error) {
	fd, err := unix.Openat(dirFD, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return unix.Stat_t{}, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG ||
		st.Uid != uint32(os.Geteuid()) || st.Mode&0022 != 0 || st.Nlink != 1 {
		return unix.Stat_t{}, os.ErrPermission
	}
	return st, nil
}

func parseProcStatStateAndPPID(raw []byte) (byte, int, bool) {
	end := bytes.LastIndexByte(raw, ')')
	if end < 0 || end+2 >= len(raw) {
		return 0, 0, false
	}
	fields := bytes.Fields(raw[end+1:])
	if len(fields) < 2 || len(fields[0]) == 0 {
		return 0, 0, false
	}
	ppid, err := strconv.Atoi(string(fields[1]))
	if err != nil {
		return 0, 0, false
	}
	return fields[0][0], ppid, true
}

func parseCmdlineBytes(raw []byte) ([]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	trimmed := bytes.TrimRight(raw, "\x00")
	if len(trimmed) == 0 {
		return nil, false
	}
	parts := bytes.Split(trimmed, []byte{0})
	args := make([]string, len(parts))
	for i, part := range parts {
		args[i] = string(part)
	}
	return args, true
}

func procDisappeared(pfs antigravityProcFS, procDir string) bool {
	_, err := pfs.ownsProc(procDir)
	return errors.Is(err, fs.ErrNotExist)
}

func procMatchesRef(pfs antigravityProcFS, proc antigravityProcessRef) bool {
	if proc.pid <= 0 || proc.identity == "" {
		return false
	}
	if proc.pidfd >= 0 && !pfs.pidfdAlive(proc.pidfd) {
		return false
	}
	current, err := pfs.processIdentity(proc.pid)
	return err == nil && current == proc.identity
}

func verifyAntigravityLineage(pfs antigravityProcFS, proc antigravityProcessRef) bool {
	if !procMatchesRef(pfs, proc) {
		return false
	}
	if proc.panePID <= 0 || proc.paneIdentity == "" {
		return false
	}
	paneCurrent, err := pfs.processIdentity(proc.panePID)
	if err != nil || paneCurrent != proc.paneIdentity {
		return false
	}
	if proc.pid == proc.panePID {
		return true
	}
	cur := proc.pid
	seen := map[int]bool{cur: true}
	for depth := 0; depth < 64; depth++ {
		raw, err := pfs.readFile(filepath.Join("/proc", strconv.Itoa(cur), "stat"))
		if err != nil {
			return false
		}
		_, ppid, ok := parseProcStatStateAndPPID(raw)
		if !ok || ppid <= 1 {
			return false
		}
		if ppid == proc.panePID {
			paneCurrent, err = pfs.processIdentity(proc.panePID)
			return err == nil && paneCurrent == proc.paneIdentity && procMatchesRef(pfs, proc)
		}
		if seen[ppid] {
			return false
		}
		seen[ppid] = true
		cur = ppid
	}
	return false
}

// findUniqueAntigravityProcess walks panePID's process tree with strict completeness:
// - captures and locks expected ProcessIdentity (+ pidfd when supported) at match time,
// - verifies parent lineage back to panePID/paneIdentity before returning,
// - treats any completeness-affecting /proc read error as unknown (fail-closed).
func findUniqueAntigravityProcess(pfs antigravityProcFS, panePID int) (antigravityProcessRef, antigravityDiscoveryState) {
	if panePID <= 0 {
		return antigravityProcessRef{pidfd: -1}, antigravityDiscoveryUnknown
	}
	paneIdentity, err := pfs.processIdentity(panePID)
	if err != nil || paneIdentity == "" {
		return antigravityProcessRef{pidfd: -1}, antigravityDiscoveryUnknown
	}
	pids := []int{panePID}
	seen := map[int]bool{panePID: true}
	found := antigravityProcessRef{pidfd: -1}
	fail := func(state antigravityDiscoveryState) (antigravityProcessRef, antigravityDiscoveryState) {
		found.close()
		return antigravityProcessRef{pidfd: -1}, state
	}

	for i := 0; i < len(pids); i++ {
		pid := pids[i]
		procDir := filepath.Join("/proc", strconv.Itoa(pid))
		owned, err := pfs.ownsProc(procDir)
		if err != nil {
			if pid != panePID && errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return fail(antigravityDiscoveryUnknown)
		}
		if !owned {
			if pid == panePID {
				return fail(antigravityDiscoveryUnknown)
			}
			continue
		}
		pidIdentity, err := pfs.processIdentity(pid)
		if err != nil || pidIdentity == "" {
			if pid != panePID && procDisappeared(pfs, procDir) {
				continue
			}
			return fail(antigravityDiscoveryUnknown)
		}
		rawStat, err := pfs.readFile(filepath.Join(procDir, "stat"))
		if err != nil {
			if pid != panePID && procDisappeared(pfs, procDir) {
				continue
			}
			return fail(antigravityDiscoveryUnknown)
		}
		state, _, ok := parseProcStatStateAndPPID(rawStat)
		if !ok {
			return fail(antigravityDiscoveryUnknown)
		}
		switch state {
		case 'T', 't', 'Z', 'X':
			continue
		}
		rawArgs, err := pfs.readFile(filepath.Join(procDir, "cmdline"))
		if err != nil {
			if pid != panePID && procDisappeared(pfs, procDir) {
				continue
			}
			return fail(antigravityDiscoveryUnknown)
		}
		if cmd, _, ok := bytes.Cut(rawArgs, []byte{0}); ok && filepath.Base(string(cmd)) == "agy" {
			if found.pid != 0 {
				return fail(antigravityDiscoveryAmbiguous)
			}
			pidfd := -1
			if pfs.pidfdOpen != nil {
				fd, fdErr := pfs.pidfdOpen(pid)
				if fdErr == nil {
					pidfd = fd
				} else if !errors.Is(fdErr, unix.ENOSYS) && !errors.Is(fdErr, unix.EPERM) {
					return fail(antigravityDiscoveryUnknown)
				}
			}
			ref := antigravityProcessRef{
				pid:          pid,
				identity:     pidIdentity,
				panePID:      panePID,
				paneIdentity: paneIdentity,
				pidfd:        pidfd,
			}
			if !procMatchesRef(pfs, ref) {
				ref.close()
				return fail(antigravityDiscoveryUnknown)
			}
			found = ref
			continue
		}
		taskDir := filepath.Join(procDir, "task")
		threads, err := pfs.readDir(taskDir)
		if err != nil {
			if pid != panePID && procDisappeared(pfs, procDir) {
				continue
			}
			return fail(antigravityDiscoveryUnknown)
		}
		for _, thread := range threads {
			children, err := pfs.readFile(filepath.Join(taskDir, thread.Name(), "children"))
			if err != nil {
				if pid != panePID && procDisappeared(pfs, procDir) {
					break
				}
				return fail(antigravityDiscoveryUnknown)
			}
			for _, child := range bytes.Fields(children) {
				childPID, err := strconv.Atoi(string(child))
				if err != nil || childPID <= 0 || seen[childPID] {
					continue
				}
				if len(pids) == 128 {
					return fail(antigravityDiscoveryUnknown)
				}
				seen[childPID] = true
				pids = append(pids, childPID)
			}
		}
	}
	if found.pid == 0 {
		return antigravityProcessRef{pidfd: -1}, antigravityDiscoveryResolved
	}
	if !verifyAntigravityLineage(pfs, found) {
		return fail(antigravityDiscoveryUnknown)
	}
	return found, antigravityDiscoveryResolved
}

// ResolveAntigravityConversation unifies conversation discovery for live interactive agy panes
// using process-level proofs only (no write-once metadata or time-based summary guessing):
//  1. --log-file FIFO relay binding (when launched via _antigravity-start)
//  2. Verified unique live process FD proof (exclusive FLOCK on presence/<uuid>.lock, then open conversations/<uuid>.db)
//  3. Host-verified lifecycle provider binding (when no live FD proof exists and CLI args do not conflict)
//  4. Explicit, unambiguous CLI --conversation / --resume / -r / --conversation-id UUID (when no live FD proof exists)
func ResolveAntigravityConversation(lockDir string, panePID int, opts AntigravityResolveOptions) (AntigravityConversation, bool) {
	return resolveAntigravityConversationWithFS(defaultAntigravityProcFS(), lockDir, panePID, opts)
}

func resolveAntigravityConversationWithFS(pfs antigravityProcFS, lockDir string, panePID int, opts AntigravityResolveOptions) (AntigravityConversation, bool) {
	proc, state := findUniqueAntigravityProcess(pfs, panePID)
	if state != antigravityDiscoveryResolved || proc.pid == 0 {
		return AntigravityConversation{}, false
	}
	defer proc.close()

	// Priority 1: --log-file FIFO relay binding.
	if lockDir != "" && pfs.readRelay != nil {
		if binding, ok := pfs.readRelay(lockDir, proc); ok {
			if !verifyAntigravityLineage(pfs, proc) {
				return AntigravityConversation{}, false
			}
			return binding, true
		}
	}
	if opts.ManagedFailed {
		return AntigravityConversation{}, false
	}
	home, err := pfs.userHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return AntigravityConversation{}, false
	}
	if !procMatchesRef(pfs, proc) {
		return AntigravityConversation{}, false
	}
	rawArgs, err := pfs.readFile(filepath.Join("/proc", strconv.Itoa(proc.pid), "cmdline"))
	if err != nil {
		return AntigravityConversation{}, false
	}
	args, ok := parseCmdlineBytes(rawArgs)
	if !ok {
		return AntigravityConversation{}, false
	}
	parsed := parseAntigravityArgs(args)
	if !parsed.interactive {
		return AntigravityConversation{}, false
	}

	fdID, fdState := detectAntigravityFDConversation(pfs, proc.pid, home)
	if fdState != antigravityDiscoveryResolved || !procMatchesRef(pfs, proc) {
		return AntigravityConversation{}, false
	}

	convID := ""
	switch {
	case fdID != "":
		// Live verified kernel presence lock / open DB always takes precedence over earlier ManagedID or startup --resume.
		convID = fdID
	case opts.ManagedID != "":
		if !agent.ValidAntigravityConversationID(opts.ManagedID) ||
			parsed.resumeInvalid ||
			(parsed.resumeID != "" && parsed.resumeID != opts.ManagedID) {
			return AntigravityConversation{}, false
		}
		convID = opts.ManagedID
	case parsed.resumeID != "" && !parsed.resumeInvalid:
		convID = parsed.resumeID
	default:
		// Without a process-level conversation proof, fail closed instead of guessing.
		return AntigravityConversation{}, false
	}

	if !verifyAntigravityLineage(pfs, proc) {
		return AntigravityConversation{}, false
	}
	return AntigravityConversation{
		Process:    proc.identity,
		Home:       home,
		ID:         convID,
		Generation: 1,
	}, true
}

func detectAntigravityFDConversation(pfs antigravityProcFS, pid int, home string) (string, antigravityDiscoveryState) {
	fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := pfs.readDir(fdDir)
	if err != nil {
		return "", antigravityDiscoveryUnknown
	}
	presenceDir := filepath.Join(home, ".gemini", "antigravity-cli", "presence")
	convDir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
	type candidate struct {
		fd string
		id string
	}
	var presenceCandidates []candidate
	var convCandidates []candidate
	for _, entry := range entries {
		target, err := pfs.readlink(filepath.Join(fdDir, entry.Name()))
		if err != nil {
			// Any unreadable FD prevents proving uniqueness -> unknown (fail-closed).
			return "", antigravityDiscoveryUnknown
		}
		dir := filepath.Dir(target)
		base := filepath.Base(target)
		switch dir {
		case presenceDir:
			if strings.HasSuffix(base, " (deleted)") {
				return "", antigravityDiscoveryUnknown
			}
			if cand, ok := strings.CutSuffix(base, ".lock"); ok && agent.ValidAntigravityConversationID(cand) {
				presenceCandidates = append(presenceCandidates, candidate{fd: entry.Name(), id: cand})
			}
		case convDir:
			if strings.HasSuffix(base, " (deleted)") {
				return "", antigravityDiscoveryUnknown
			}
			if cand, ok := strings.CutSuffix(base, ".db"); ok && agent.ValidAntigravityConversationID(cand) {
				convCandidates = append(convCandidates, candidate{fd: entry.Name(), id: cand})
			}
		}
	}

	// Priority 2a: exclusive FLOCK ADVISORY WRITE on presence/<uuid>.lock.
	if len(presenceCandidates) > 0 {
		dirFD, err := pfs.openSafeDir(home, ".gemini", "antigravity-cli", "presence")
		if err != nil {
			return "", antigravityDiscoveryUnknown
		}
		if dirFD >= 0 {
			defer unix.Close(dirFD)
		}
		locked := map[string]struct{}{}
		for _, cand := range presenceCandidates {
			st, err := pfs.statSafeFile(dirFD, cand.id+".lock")
			if err != nil {
				return "", antigravityDiscoveryUnknown
			}
			info, err := pfs.readFile(filepath.Join("/proc", strconv.Itoa(pid), "fdinfo", cand.fd))
			if err != nil {
				return "", antigravityDiscoveryUnknown
			}
			if fdInfoMatchesPresenceLock(info, pid, uint64(st.Ino)) {
				locked[cand.id] = struct{}{}
			}
		}
		if len(locked) > 1 {
			return "", antigravityDiscoveryAmbiguous
		}
		for only := range locked {
			return only, antigravityDiscoveryResolved
		}
	}

	// Priority 2b: unique open conversations/<uuid>.db FD when no presence lock is held.
	if len(convCandidates) > 0 {
		dirFD, err := pfs.openSafeDir(home, ".gemini", "antigravity-cli", "conversations")
		if err != nil {
			return "", antigravityDiscoveryUnknown
		}
		if dirFD >= 0 {
			defer unix.Close(dirFD)
		}
		opened := map[string]struct{}{}
		for _, cand := range convCandidates {
			st, err := pfs.statSafeFile(dirFD, cand.id+".db")
			if err != nil {
				return "", antigravityDiscoveryUnknown
			}
			info, err := pfs.readFile(filepath.Join("/proc", strconv.Itoa(pid), "fdinfo", cand.fd))
			if err != nil {
				return "", antigravityDiscoveryUnknown
			}
			if fdInfoMatchesInode(info, uint64(st.Ino)) {
				opened[cand.id] = struct{}{}
			}
		}
		if len(opened) > 1 {
			return "", antigravityDiscoveryAmbiguous
		}
		for only := range opened {
			return only, antigravityDiscoveryResolved
		}
	}
	return "", antigravityDiscoveryResolved
}

func fdInfoMatchesInode(raw []byte, inode uint64) bool {
	want := strconv.FormatUint(inode, 10)
	for _, line := range strings.Split(string(raw), "\n") {
		if val, ok := strings.CutPrefix(line, "ino:"); ok {
			return strings.TrimSpace(val) == want
		}
	}
	return false
}

func fdInfoMatchesPresenceLock(raw []byte, pid int, inode uint64) bool {
	if !fdInfoMatchesInode(raw, inode) {
		return false
	}
	wantPID := strconv.Itoa(pid)
	wantInoSuffix := ":" + strconv.FormatUint(inode, 10)
	for _, line := range strings.Split(string(raw), "\n") {
		rest, ok := strings.CutPrefix(line, "lock:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) >= 6 &&
			fields[1] == "FLOCK" &&
			fields[2] == "ADVISORY" &&
			fields[3] == "WRITE" &&
			fields[4] == wantPID &&
			strings.HasSuffix(fields[5], wantInoSuffix) {
			return true
		}
	}
	return false
}
