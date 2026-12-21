package mcode

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/fsguard"
	"github.com/ybz21/Roami/internal/memguard"
)

func MatchesProcess(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	if len(argv) > 1 && (filepath.Base(argv[0]) == "node" || filepath.Base(argv[0]) == "nodejs") {
		argv = argv[1:]
	}
	binary := filepath.Base(argv[0])
	if binary != "minimax-code" && binary != "mcode" &&
		(binary != "cli.js" || !strings.Contains(filepath.ToSlash(argv[0]), "/node_modules/@minimax-ai/code/")) {
		return false
	}
	if len(argv) > 1 {
		switch argv[1] {
		case "acp", "app-server", "exec", "init", "login", "logout", "update", "app", "provider", "plugin", "mcp", "ppt", "--help", "--version":
			return false
		}
	}
	return true
}

func procFile(pid int, name string, limit int64) ([]byte, error) {
	if pid <= 1 {
		return nil, os.ErrInvalid
	}
	f, err := os.Open(filepath.Join("/proc", strconv.Itoa(pid), name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, os.ErrInvalid
	}
	return data, err
}

func ProcessArgv(pid int) []string {
	raw, err := procFile(pid, "cmdline", 2<<20)
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
}

func procEnvironment(pid int) (map[string]string, error) {
	raw, err := procFile(pid, "environ", 2<<20)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, value := range strings.Split(string(raw), "\x00") {
		key, value, ok := strings.Cut(value, "=")
		if ok {
			env[key] = value
		}
	}
	return env, nil
}

func processIdentity(pid int) (int, string, error) {
	raw, err := procFile(pid, "stat", 8192)
	if err != nil {
		return 0, "", err
	}
	end := strings.LastIndexByte(string(raw), ')')
	fields := strings.Fields(string(raw[end+1:]))
	if end < 0 || len(fields) < 20 || fields[19] == "" {
		return 0, "", os.ErrInvalid
	}
	parent, err := strconv.Atoi(fields[1])
	return parent, fields[19], err
}

func StartToken(pid int) string {
	_, token, err := processIdentity(pid)
	if err != nil {
		return ""
	}
	return token
}

func WithinPane(pid, root int, rootToken string) bool {
	if root <= 1 || rootToken == "" {
		return false
	}
	for depth := 0; pid > 1 && depth < 32; depth++ {
		parent, token, err := processIdentity(pid)
		if err != nil {
			return false
		}
		if pid == root {
			return token == rootToken
		}
		pid = parent
	}
	return false
}

// PaneProcessProof pins the original in-pane provider and its ancestry.
type PaneProcessProof struct {
	RootPID                     int
	Scope                       string
	Processes, ForeignProcesses map[int]string
}

func (b PaneProcessProof) contains(pid int, read func(int) (int, string, error), scoped func(int) (string, []int, error)) bool {
	if b.RootPID <= 1 || b.Scope == "" || b.Processes[b.RootPID] == "" || b.Processes[pid] == "" {
		return false
	}
	scope, peers, err := scoped(b.RootPID)
	if err != nil || scope != b.Scope || !slices.Contains(peers, b.RootPID) || !slices.Contains(peers, pid) {
		return false
	}
	for depth := 0; pid > 1 && depth < 32; depth++ {
		parent, token, err := read(pid)
		if err != nil || token == "" || b.Processes[pid] != token || b.ForeignProcesses[pid] == token || !slices.Contains(peers, pid) {
			return false
		}
		if pid == b.RootPID {
			return true
		}
		pid = parent
	}
	return false
}

func (b PaneProcessProof) Matches(pid int, home string) bool {
	check := func() bool { return b.contains(pid, processIdentity, memguard.ScopeProcesses) }
	env, err := procEnvironment(pid)
	return err == nil && env[DataDirEnv] == home && check() && LiveStore(pid, home) && check()
}

// The native hook runner retains a small environment; recover the pane from its MCode parent.
func HookPane(pid int, home string) (session, pane string) {
	for depth := 0; pid > 1 && depth < 16; depth++ {
		if MatchesProcess(ProcessArgv(pid)) {
			env, err := procEnvironment(pid)
			if err != nil || env[DataDirEnv] != home {
				return "", ""
			}
			return env["ROAMI_SESSION"], env["ROAMI_PANE"]
		}
		var err error
		if pid, _, err = processIdentity(pid); err != nil {
			return "", ""
		}
	}
	return "", ""
}

func LiveStore(pid int, home string) bool {
	if !filepath.IsAbs(home) || !MatchesProcess(ProcessArgv(pid)) {
		return false
	}
	env, err := procEnvironment(pid)
	if err != nil || env[DataDirEnv] != "" && env[DataDirEnv] != home {
		return false
	}
	root, err := openHome(home)
	if err != nil {
		return false
	}
	defer root.Close()
	source, err := storeDirectory(root, filepath.Dir(databasePath))
	if err != nil {
		return false
	}
	defer source.Close()
	file, err := openPrivate(source, filepath.Base(databasePath))
	if err != nil {
		return false
	}
	defer file.Close()
	current, err := file.Stat()
	if err != nil {
		return false
	}
	return liveStoreFD(filepath.Join("/proc", strconv.Itoa(pid), "fd"), filepath.Join(home, databasePath), current)
}

func liveStoreFD(dirPath, path string, current os.FileInfo) bool {
	dir, err := os.Open(dirPath)
	if err != nil {
		return false
	}
	defer dir.Close()
	entries, err := dir.Readdirnames(1025)
	if err != nil && !errors.Is(err, io.EOF) || len(entries) > 1024 {
		return false
	}
	found := false
	for _, fd := range entries {
		link := filepath.Join(dir.Name(), fd)
		target, err := os.Readlink(link)
		if err != nil {
			return false
		}
		if strings.HasSuffix(target, " (deleted)") && strings.HasPrefix(target, path) {
			return false
		}
		if target == path {
			info, err := os.Stat(link)
			if err != nil || !os.SameFile(info, current) || !fsguard.OwnedByCurrentUser(info) {
				return false
			}
			found = true
		}
	}
	return found
}

func ResolveHome(pid int) (home, resumeID string, ok bool) {
	if pid <= 1 || !InteractiveProcess(pid) {
		return "", "", false
	}
	argv := ProcessArgv(pid)
	env, err := procEnvironment(pid)
	if err != nil || !MatchesProcess(argv) {
		return "", "", false
	}
	explicit, valid := profileArg(argv)
	if !valid {
		return "", "", false
	}
	home = env[DataDirEnv]
	if home == "" {
		profile := explicit
		if profile == "" {
			profile = env["MINIMAX_PROFILE"]
		}
		home = profileHome(env["HOME"], profile)
		if home == "" {
			return "", "", false
		}
		if explicit == "" && !LiveStore(pid, home) {
			home = profileFromFD(pid, env["HOME"])
		}
	}
	if !LiveStore(pid, home) {
		return "", "", false
	}
	return home, ResumeID(argv), true
}

func discoverIDInDB(ctx context.Context, db *sql.DB, pid int, directory string, started time.Time) (string, error) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT
		CASE WHEN typeof(s.session_id) = 'text' AND length(CAST(s.session_id AS BLOB)) = 36 THEN s.session_id END
		FROM local_runtime_turn_ingress i JOIN local_runtime_sessions s ON s.session_id = i.session_id
		WHERE i.accepted_at_ms >= ? AND s.workspace_dir = ? AND s.parent_session_id IS NULL
		AND s.archived = 0 AND s.session_kind = 'conversation' AND length(CAST(i.input_metadata_json AS BLOB)) <= 16384
		AND CASE WHEN json_valid(i.input_metadata_json) THEN
			json_extract(i.input_metadata_json,'$.pluginHookSession.ownership.claimId') LIKE ? END
		LIMIT 2`, started.UnixMilli(), directory, fmt.Sprintf("turn-lease:%d:%%", pid))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var id string
	for rows.Next() {
		var candidate string
		if rows.Scan(&candidate) != nil || id != "" || !ValidConversationID(candidate) {
			return "", os.ErrInvalid
		}
		id = candidate
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if !ValidConversationID(id) {
		return "", os.ErrNotExist
	}
	return id, nil
}

func Discover(pid int, directory string, started time.Time) (home, id string) {
	home, session, err := DiscoverSession(pid, directory, started)
	if err != nil {
		return "", ""
	}
	return home, session.ID
}

// DiscoverSession resolves the MCode home, conversation ID, and Session row in one store snapshot.
func DiscoverSession(pid int, directory string, started time.Time) (home string, session Session, err error) {
	if started.IsZero() || !filepath.IsAbs(directory) {
		return "", Session{}, os.ErrInvalid
	}
	home, resumeID, ok := ResolveHome(pid)
	if !ok {
		return "", Session{}, os.ErrNotExist
	}
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		if resumeID != "" {
			if found, lerr := lookup(ctx, db, resumeID); lerr == nil && found.Directory == directory {
				session = found
				return nil
			}
		}
		// The TUI replaces argv with its process title, or an explicit --session may refer to a
		// missing/moved row; fall back to DB discovery by PID/directory/start time.
		id, derr := discoverIDInDB(ctx, db, pid, directory, started)
		if derr != nil {
			return derr
		}
		found, lerr := lookup(ctx, db, id)
		if lerr != nil || found.Directory != directory {
			if lerr == nil {
				lerr = os.ErrNotExist
			}
			return lerr
		}
		session = found
		return nil
	})
	if err != nil {
		return "", Session{}, err
	}
	return home, session, nil
}

func profileFromFD(pid int, userHome string) string {
	if !filepath.IsAbs(userHome) {
		return ""
	}
	dir, err := os.Open(filepath.Join("/proc", strconv.Itoa(pid), "fd"))
	if err != nil {
		return ""
	}
	defer dir.Close()
	fds, err := dir.Readdirnames(1025)
	if err != nil && !errors.Is(err, io.EOF) || len(fds) > 1024 {
		return ""
	}
	var home string
	for _, fd := range fds {
		target, err := os.Readlink(filepath.Join(dir.Name(), fd))
		if err != nil {
			return ""
		}
		candidate := strings.TrimSuffix(target, "/"+databasePath)
		base := filepath.Base(candidate)
		profile, named := strings.CutPrefix(base, ".minimax-")
		if base == ".minimax" {
			profile = "default"
		} else if !named || !validProfile(profile) {
			continue
		}
		if candidate == target || profileHome(userHome, profile) != candidate {
			continue
		}
		if home != "" && candidate != home {
			return ""
		}
		home = candidate
	}
	return home
}
