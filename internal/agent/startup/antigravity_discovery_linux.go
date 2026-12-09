//go:build linux

package agentstartup

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/terminal"
	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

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

func readProcessArgv(procDir string) ([]string, bool) {
	raw, err := os.ReadFile(filepath.Join(procDir, "cmdline"))
	if err != nil || len(raw) == 0 {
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

// ResolveAntigravityConversation unifies conversation discovery for all live interactive agy panes:
//  1. --log-file FIFO relay binding (existing highest-trust path)
//  2. Host-verified lifecycle provider binding or non-contradicted session metadata UUID
//  3. Explicit CLI --conversation / --resume / -r / --conversation-id UUID
//  4. Live process FD proof (exclusive FLOCK on presence/<uuid>.lock, then open conversations/<uuid>.db),
//     falling back to sole-process workspace summary matching only when unambiguous.
func ResolveAntigravityConversation(lockDir string, panePID int, opts AntigravityResolveOptions) (AntigravityConversation, bool) {
	pid, ok := findUniqueAntigravityPID(panePID)
	if !ok {
		return AntigravityConversation{}, false
	}
	// Priority 1: --log-file FIFO relay binding.
	if lockDir != "" {
		if binding, ok := readAntigravityConversation(lockDir, pid); ok {
			return binding, true
		}
	}
	if opts.ManagedFailed {
		return AntigravityConversation{}, false
	}
	inspector := terminal.UnixBackend{}
	token, err := inspector.ProcessIdentity(pid)
	if err != nil {
		return AntigravityConversation{}, false
	}
	home, err := agent.AntigravityUserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return AntigravityConversation{}, false
	}
	procDir := filepath.Join("/proc", strconv.Itoa(pid))
	if !ownsAntigravityProcess(procDir) {
		return AntigravityConversation{}, false
	}
	args, ok := readProcessArgv(procDir)
	if !ok {
		return AntigravityConversation{}, false
	}
	parsed := parseAntigravityArgs(args)
	if !parsed.interactive {
		return AntigravityConversation{}, false
	}
	fdID, fdUnsafe := detectAntigravityFDConversation(pid, home)
	if fdUnsafe {
		return AntigravityConversation{}, false
	}
	current, err := inspector.ProcessIdentity(pid)
	if err != nil || current != token {
		return AntigravityConversation{}, false
	}

	convID := ""
	switch {
	case opts.ManagedID != "":
		if !agent.ValidAntigravityConversationID(opts.ManagedID) {
			return AntigravityConversation{}, false
		}
		convID = opts.ManagedID
	case opts.MetadataID != "" && agent.ValidAntigravityConversationID(opts.MetadataID) &&
		(parsed.resumeID == "" || parsed.resumeID == opts.MetadataID) &&
		(fdID == "" || fdID == opts.MetadataID):
		convID = opts.MetadataID
	case fdID != "":
		// Live kernel presence lock reflects the currently active conversation even after /new or /resume in TUI.
		convID = fdID
	case parsed.resumeID != "" && !parsed.resumeInvalid:
		convID = parsed.resumeID
	case !opts.Managed && !parsed.resumeInvalid:
		convID = detectAntigravityWorkspaceConversation(pid, home)
	}

	current, err = inspector.ProcessIdentity(pid)
	if err != nil || current != token {
		return AntigravityConversation{}, false
	}
	return AntigravityConversation{
		Process:    token,
		Home:       home,
		ID:         convID,
		Generation: 1,
	}, true
}

func detectAntigravityFDConversation(pid int, home string) (id string, failClosed bool) {
	fdDir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
	entries, err := os.ReadDir(fdDir)
	if err != nil {
		return "", false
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
		target, err := os.Readlink(filepath.Join(fdDir, entry.Name()))
		if err != nil {
			continue
		}
		dir := filepath.Dir(target)
		base := filepath.Base(target)
		switch dir {
		case presenceDir:
			if cand, ok := strings.CutSuffix(base, ".lock"); ok && agent.ValidAntigravityConversationID(cand) {
				presenceCandidates = append(presenceCandidates, candidate{fd: entry.Name(), id: cand})
			}
		case convDir:
			if cand, ok := strings.CutSuffix(base, ".db"); ok && agent.ValidAntigravityConversationID(cand) {
				convCandidates = append(convCandidates, candidate{fd: entry.Name(), id: cand})
			}
		}
	}

	// Priority 4a: exclusive FLOCK ADVISORY WRITE on presence/<uuid>.lock.
	if len(presenceCandidates) > 0 {
		dirFD, err := openSafeAntigravityDir(home, ".gemini", "antigravity-cli", "presence")
		if err != nil {
			return "", errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ELOOP)
		}
		defer unix.Close(dirFD)
		locked := map[string]struct{}{}
		for _, cand := range presenceCandidates {
			st, err := statSafeAntigravityRegularFile(dirFD, cand.id+".lock")
			if err != nil {
				if errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ELOOP) {
					return "", true
				}
				continue
			}
			info, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "fdinfo", cand.fd))
			if err != nil {
				continue
			}
			if fdInfoMatchesPresenceLock(info, pid, uint64(st.Ino)) {
				locked[cand.id] = struct{}{}
			}
		}
		if len(locked) > 1 {
			return "", true
		}
		for only := range locked {
			return only, false
		}
	}

	// Priority 4b: unique open conversations/<uuid>.db FD when no presence lock is held.
	if len(convCandidates) > 0 {
		dirFD, err := openSafeAntigravityDir(home, ".gemini", "antigravity-cli", "conversations")
		if err != nil {
			return "", errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ELOOP)
		}
		defer unix.Close(dirFD)
		opened := map[string]struct{}{}
		for _, cand := range convCandidates {
			st, err := statSafeAntigravityRegularFile(dirFD, cand.id+".db")
			if err != nil {
				if errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.ELOOP) {
					return "", true
				}
				continue
			}
			info, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "fdinfo", cand.fd))
			if err != nil {
				continue
			}
			if fdInfoMatchesInode(info, uint64(st.Ino)) {
				opened[cand.id] = struct{}{}
			}
		}
		if len(opened) > 1 {
			return "", true
		}
		for only := range opened {
			return only, false
		}
	}
	return "", false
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

func normalizeDir(dir string) string {
	if dir == "" || !filepath.IsAbs(dir) || strings.HasSuffix(dir, " (deleted)") {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(dir)
}

func soleLiveAntigravityInDir(pid int, dir string) bool {
	if dir == "" {
		return false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, entry := range entries {
		other, err := strconv.Atoi(entry.Name())
		if err != nil || other <= 0 || other == pid {
			continue
		}
		procDir := filepath.Join("/proc", entry.Name())
		if !ownsAntigravityProcess(procDir) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(procDir, "stat"))
		end := bytes.LastIndexByte(raw, ')')
		if err != nil || end < 0 || end+2 >= len(raw) {
			continue
		}
		switch raw[end+2] {
		case 'T', 't', 'Z', 'X':
			continue
		}
		args, ok := readProcessArgv(procDir)
		if !ok || filepath.Base(args[0]) != "agy" || !parseAntigravityArgs(args).interactive {
			continue
		}
		otherCwd, err := os.Readlink(filepath.Join(procDir, "cwd"))
		if err != nil {
			// Cannot prove the sibling agy is in a different directory -> fail-closed.
			return false
		}
		if normalizeDir(otherCwd) == dir {
			return false
		}
	}
	return true
}

func detectAntigravityWorkspaceConversation(pid int, home string) string {
	rawCwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd"))
	if err != nil {
		return ""
	}
	cwd := normalizeDir(rawCwd)
	if cwd == "" || !soleLiveAntigravityInDir(pid, cwd) {
		return ""
	}
	procInfo, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid)))
	if err != nil {
		return ""
	}
	started := procInfo.ModTime()
	cliDirFD, err := openSafeAntigravityDir(home, ".gemini", "antigravity-cli")
	if err != nil {
		return ""
	}
	defer unix.Close(cliDirFD)
	if _, err := statSafeAntigravityRegularFile(cliDirFD, "conversation_summaries.db"); err != nil {
		return ""
	}
	for _, sidecar := range []string{"conversation_summaries.db-wal", "conversation_summaries.db-shm"} {
		if _, err := statSafeAntigravityRegularFile(cliDirFD, sidecar); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ""
		}
	}
	dbPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	dsn := (&url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=ro&_pragma=busy_timeout(200)"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return ""
	}
	defer db.Close()
	rows, err := db.Query(`SELECT conversation_id, workspace_uris, last_modified_time
		FROM conversation_summaries
		WHERE parent_conversation_id = '' AND killed = 0`)
	if err != nil {
		return ""
	}
	defer rows.Close()
	cutoff := started.Add(-3 * time.Second)
	found := ""
	for rows.Next() {
		var convID, urisRaw string
		var modifiedRaw any
		if rows.Scan(&convID, &urisRaw, &modifiedRaw) != nil {
			continue
		}
		if !agent.ValidAntigravityConversationID(convID) || !workspaceURIsMatchDir(urisRaw, cwd) {
			continue
		}
		modified, ok := parseAntigravitySummaryTime(modifiedRaw)
		if !ok || modified.Before(cutoff) {
			continue
		}
		tf, err := OpenAntigravityTranscript(AntigravityConversation{Home: home, ID: convID})
		if err != nil {
			continue
		}
		_ = tf.Close()
		if found != "" && found != convID {
			return ""
		}
		found = convID
	}
	if rows.Err() != nil {
		return ""
	}
	return found
}

func workspaceURIsMatchDir(raw, cwd string) bool {
	if raw == "" || cwd == "" {
		return false
	}
	var uris []string
	if json.Unmarshal([]byte(raw), &uris) != nil {
		return false
	}
	for _, item := range uris {
		u, err := url.Parse(item)
		if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
			continue
		}
		if normalizeDir(u.Path) == cwd {
			return true
		}
	}
	return false
}

func parseAntigravitySummaryTime(raw any) (time.Time, bool) {
	switch v := raw.(type) {
	case time.Time:
		return v, !v.IsZero()
	case []byte:
		return parseAntigravitySummaryTime(string(v))
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}, false
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999999Z07:00",
			"2006-01-02 15:04:05Z07:00",
			"2006-01-02 15:04:05.999999999 -0700 MST",
			"2006-01-02 15:04:05.999999999",
			"2006-01-02 15:04:05",
		} {
			if t, err := time.Parse(layout, s); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}
