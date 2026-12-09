package mcode

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/fsguard"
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

func parent(pid int) (int, error) {
	raw, err := procFile(pid, "stat", 8192)
	if err != nil {
		return 0, err
	}
	end := strings.LastIndexByte(string(raw), ')')
	fields := strings.Fields(string(raw[end+1:]))
	if end < 0 || len(fields) < 2 {
		return 0, os.ErrInvalid
	}
	return strconv.Atoi(fields[1])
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
		if pid, err = parent(pid); err != nil {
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
	path := filepath.Join(home, databasePath)
	current, err := os.Lstat(path)
	if err != nil || !privateFile(current) {
		return false
	}
	dir, err := os.Open(filepath.Join("/proc", strconv.Itoa(pid), "fd"))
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

func Discover(pid int, directory string, started time.Time) (home, id string) {
	if pid <= 1 || started.IsZero() || !filepath.IsAbs(directory) {
		return "", ""
	}
	argv := ProcessArgv(pid)
	env, err := procEnvironment(pid)
	if err != nil || !MatchesProcess(argv) {
		return "", ""
	}
	home = env[DataDirEnv]
	if home == "" {
		profile := env["MINIMAX_PROFILE"]
		for i := 1; i+1 < len(argv); i++ {
			if argv[i] == "--profile" {
				profile = argv[i+1]
				break
			}
		}
		home = profileHome(env["HOME"], profile)
	}
	if !LiveStore(pid, home) {
		return "", ""
	}
	if id = ResumeID(argv); id != "" {
		session, err := Lookup(home, id)
		if err == nil && session.Directory == directory {
			return home, id
		}
		return "", ""
	}
	// The TUI replaces argv with its process title. Only a recorded turn owner can
	// identify a manually opened conversation after the original argv is lost.
	err = withDB(home, func(ctx context.Context, db *sql.DB) error {
		rows, err := db.QueryContext(ctx, `SELECT DISTINCT s.session_id
			FROM local_runtime_turn_ingress i JOIN local_runtime_sessions s ON s.session_id = i.session_id
			WHERE i.accepted_at_ms >= ? AND s.workspace_dir = ? AND s.parent_session_id IS NULL
			AND s.archived = 0 AND s.session_kind = 'conversation' AND length(i.input_metadata_json) <= 16384
			AND CASE WHEN json_valid(i.input_metadata_json) THEN
				json_extract(i.input_metadata_json,'$.pluginHookSession.ownership.claimId') LIKE ? END
			LIMIT 2`, started.UnixMilli(), directory, fmt.Sprintf("turn-lease:%d:%%", pid))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var candidate string
			if rows.Scan(&candidate) != nil || id != "" || !ValidConversationID(candidate) {
				return os.ErrInvalid
			}
			id = candidate
		}
		return rows.Err()
	})
	if err != nil || !ValidConversationID(id) {
		return "", ""
	}
	return home, id
}
