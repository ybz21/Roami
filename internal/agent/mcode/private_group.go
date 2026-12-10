package mcode

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
)

func verifyPrivateGroup(uid, egid, gid uint32, passwd, group, nss io.Reader, sssSocket func() error) bool {
	if gid == 0 || gid != egid || !localAccountSources(nss, sssSocket) {
		return false
	}

	var user string
	if !accountRecords(passwd, 7, func(fields []string, id uint32) bool {
		primary, err := strconv.ParseUint(fields[3], 10, 32)
		if err != nil {
			return false
		}
		if id != uid {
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
	return accountRecords(group, 4, func(fields []string, id uint32) bool {
		if id != gid && fields[0] != user {
			return true
		}
		if found || id != gid || fields[0] != user || fields[3] != "" && fields[3] != user {
			return false
		}
		found = true
		return true
	}) && found
}

func accountRecords(r io.Reader, count int, check func([]string, uint32) bool) bool {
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
		id, err := strconv.ParseUint(fields[2], 10, 32)
		if err != nil || !check(fields, uint32(id)) {
			return false
		}
	}
	return scan.Err() == nil
}

func localAccountSources(nss io.Reader, sssSocket func() error) bool {
	scan := bufio.NewScanner(nss)
	seen := map[string]bool{}
	for scan.Scan() {
		line, _, _ := strings.Cut(scan.Text(), "#")
		database, sources, ok := strings.Cut(line, ":")
		database = strings.TrimSpace(database)
		// A remote passwd user could also have the group's GID as its primary GID.
		if database != "group" && database != "passwd" {
			continue
		}
		if !ok || seen[database] {
			return false
		}
		local := false
		for _, source := range strings.Fields(sources) {
			switch source {
			case "files", "compat":
				local = true
			case "systemd":
			case "sss":
				if !errors.Is(sssSocket(), os.ErrNotExist) {
					return false
				}
			default:
				return false
			}
		}
		if !local {
			return false
		}
		seen[database] = true
	}
	return seen["group"] && scan.Err() == nil
}
