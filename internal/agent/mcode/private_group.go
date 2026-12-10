package mcode

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
)

func verifyPrivateGroup(uid, egid, gid uint32, passwd, group, gshadow, nss io.Reader, sssSocket func() error, localUserDB func() bool) bool {
	if gid == 0 || gid != egid || !localAccountSources(nss, gid, sssSocket, localUserDB) {
		return false
	}

	var user string
	if !accountRecords(passwd, 7, func(fields []string) bool {
		id, idErr := strconv.ParseUint(fields[2], 10, 32)
		primary, primaryErr := strconv.ParseUint(fields[3], 10, 32)
		if idErr != nil || primaryErr != nil {
			return false
		}
		if uint32(id) != uid {
			return uint32(primary) != gid
		}
		if uint32(primary) != gid || user != "" {
			return false
		}
		user = fields[0]
		return true
	}) || user == "" {
		return false
	}

	found := false
	if !accountRecords(group, 4, func(fields []string) bool {
		id, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil {
			return false
		}
		if uint32(id) != gid && fields[0] != user {
			return true
		}
		if found || uint32(id) != gid || fields[0] != user || fields[3] != "" && fields[3] != user {
			return false
		}
		if fields[1] != "x" && !disabledGroupPassword(fields[1]) {
			return false
		}
		found = true
		return true
	}) || !found {
		return false
	}
	return gshadow == nil || accountRecords(gshadow, 4, func(fields []string) bool {
		return fields[0] != user || disabledGroupPassword(fields[1]) &&
			(fields[2] == "" || fields[2] == user) && (fields[3] == "" || fields[3] == user)
	})
}

func disabledGroupPassword(value string) bool {
	switch value {
	case "", "!", "!!", "*":
		return true
	}
	return false
}

func accountRecords(r io.Reader, count int, check func([]string) bool) bool {
	scan := bufio.NewScanner(r)
	names := map[string]bool{}
	for scan.Scan() {
		line := scan.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) != count {
			return false
		}
		name := fields[0]
		// Compat directives can introduce remote accounts.
		if name == "" || name[0] == '+' || name[0] == '-' || strings.ContainsAny(name, " \t\r\n\x00,") || names[name] {
			return false
		}
		names[name] = true
		if !check(fields) {
			return false
		}
	}
	return scan.Err() == nil
}

const nssWhitespace = " \t\r\n\v\f"

func cutNSSWord(line string) (word, rest string) {
	if end := strings.IndexAny(line, nssWhitespace+"["); end >= 0 {
		return line[:end], strings.TrimLeft(line[end:], nssWhitespace)
	}
	return line, ""
}

func validNSSActions(actions string) bool {
	actions = strings.Trim(actions, nssWhitespace)
	if actions == "" {
		return false
	}
	for actions != "" {
		status, rest, ok := strings.Cut(actions, "=")
		if !ok {
			return false
		}
		status = strings.TrimPrefix(strings.TrimRight(status, nssWhitespace), "!")
		switch strings.ToLower(status) {
		case "success", "notfound", "unavail", "tryagain":
		default:
			return false
		}
		action, rest := cutNSSWord(strings.TrimLeft(rest, nssWhitespace))
		switch strings.ToLower(action) {
		case "return", "continue", "merge":
		default:
			return false
		}
		actions = rest
	}
	return true
}

func localAccountSources(nss io.Reader, gid uint32, sssSocket func() error, localUserDB func() bool) bool {
	scan := bufio.NewScanner(nss)
	seen := map[string]bool{}
	var usesSSS, usesSystemd bool
	for scan.Scan() {
		line, _, _ := strings.Cut(scan.Text(), "#")
		database, sources, ok := strings.Cut(line, ":")
		database = strings.TrimSpace(database)
		if database != "group" && database != "passwd" && database != "initgroups" {
			continue
		}
		if !ok || seen[database] {
			return false
		}
		local := false
		sources = strings.TrimLeft(sources, nssWhitespace)
		for sources != "" {
			source, rest := cutNSSWord(sources)
			switch source {
			case "files", "compat":
				local = true
			case "systemd":
				usesSystemd = true
			case "sss":
				usesSSS = true
			default:
				return false
			}
			if bracket, ok := strings.CutPrefix(rest, "["); ok {
				actions, after, closed := strings.Cut(bracket, "]")
				if !closed || !validNSSActions(actions) {
					return false
				}
				rest = strings.TrimLeft(after, nssWhitespace)
			}
			sources = rest
		}
		if !local {
			return false
		}
		seen[database] = true
	}
	return scan.Err() == nil && seen["passwd"] && seen["group"] &&
		(!usesSSS || errors.Is(sssSocket(), os.ErrNotExist)) &&
		(!usesSystemd || gid < 60000 && localUserDB())
}
