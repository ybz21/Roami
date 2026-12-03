package webapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/webclient"
	"golang.org/x/term"
)

func Run(group string, args []string) int {
	if group == "project" && len(args) > 0 && args[0] == "okr" {
		return runProjectOKR(args[1:])
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_ = clihelp.GroupPage(group).Render(os.Stdout)
		return 0
	}
	sub := args[0]
	fs := clihelp.NewCommandFlags(group + " " + sub)
	server := fs.String("server", "", "Roami 服务地址")
	asJSON := fs.Bool("json", false, "JSON 输出")
	stdin := fs.Bool("stdin", false, "从 stdin 读取登录 JSON")
	identityOnly := fs.Bool("identity", false, "只读取登记项目身份，不扫描会话和工作树")
	provisionKey := fs.String("provision-key", "", "idempotent exclusive new-project key")
	baseDir := fs.String("base-dir", "", "parent directory for a provisioned project")
	name := fs.String("name", "", "显示名")
	clone := fs.String("clone", "", "克隆地址")
	pinned := fs.String("pinned", "", "true/false")
	agent := fs.String("agent", "", "默认 agent")
	base := fs.String("base", "", "默认基准")
	// Flags may follow the positional ID/path, as in the public examples.
	var positionals, options []string
	for i := 1; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			options = append(options, args[i])
			if !strings.Contains(args[i], "=") && args[i] != "--json" && args[i] != "--stdin" && args[i] != "--identity" && i+1 < len(args) {
				i++
				options = append(options, args[i])
			}
		} else {
			positionals = append(positionals, args[i])
		}
	}
	if err := fs.Parse(options); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	fail := func(err error) int {
		var af *webclient.Failure
		if *asJSON {
			if errors.As(err, &af) {
				fmt.Println(string(af.Raw))
			} else {
				b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": "CLI_ERROR", "message": err.Error()}})
				fmt.Println(string(b))
			}
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	a, err := webclient.Connect(*server)
	if err != nil {
		return fail(err)
	}
	if group == "auth" {
		switch sub {
		case "login":
			var body struct {
				Password string `json:"password"`
				Code     string `json:"code"`
			}
			if *stdin {
				if err := json.NewDecoder(io.LimitReader(os.Stdin, 65536)).Decode(&body); err != nil {
					return fail(err)
				}
			} else {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return fail(fmt.Errorf("非交互登录请使用 --stdin 输入 password/code JSON"))
				}
				fmt.Fprint(os.Stderr, "Password: ")
				b, e := term.ReadPassword(int(os.Stdin.Fd()))
				fmt.Fprintln(os.Stderr)
				if e != nil {
					return fail(e)
				}
				body.Password = string(b)
				fmt.Fprint(os.Stderr, "TOTP（未启用时留空）: ")
				body.Code, _ = bufio.NewReader(os.Stdin).ReadString('\n')
				body.Code = strings.TrimSpace(body.Code)
			}
			raw, e := a.Request("POST", "/api/login", body)
			if e != nil {
				return fail(e)
			}
			if e = a.SaveCredentials(); e != nil {
				return fail(e)
			}
			fmt.Println(string(raw))
			return 0
		case "logout":
			raw, e := a.Request("POST", "/api/logout", nil)
			a.RemoveCredentials()
			if e != nil {
				return fail(e)
			}
			fmt.Println(string(raw))
			return 0
		case "status":
			raw, e := a.Request("GET", "/api/me", nil)
			if e != nil {
				return fail(e)
			}
			fmt.Println(string(raw))
			return 0
		default:
			return fail(fmt.Errorf("未知 auth 命令 %q", sub))
		}
	}
	target := ""
	if len(positionals) > 0 {
		target = positionals[0]
	}
	var raw json.RawMessage
	switch sub {
	case "ls":
		raw, err = a.Request("GET", "/api/projects", nil)
	case "sessions":
		if target == "" {
			return fail(fmt.Errorf("需要 project ID"))
		}
		raw, err = a.Request("GET", "/api/projects?sessionProject="+url.QueryEscape(target), nil)
	case "show":
		if target == "" {
			return fail(fmt.Errorf("需要 project ID"))
		}
		path := "/api/projects"
		if *identityOnly {
			path += "?identity=" + url.QueryEscape(target)
		}
		raw, err = a.Request("GET", path, nil)
		if err == nil {
			var envelope struct {
				Data struct {
					Projects []json.RawMessage `json:"projects"`
				} `json:"data"`
			}
			if err = json.Unmarshal(raw, &envelope); err == nil {
				var found json.RawMessage
				for _, item := range envelope.Data.Projects {
					var v struct {
						Key string `json:"key"`
					}
					_ = json.Unmarshal(item, &v)
					if v.Key == target {
						found = item
						break
					}
				}
				if found == nil {
					err = fmt.Errorf("UNKNOWN_PROJECT: %s", target)
				} else {
					raw, _ = json.Marshal(map[string]any{"data": found})
				}
			}
		}
	case "create":
		if target == "" && *provisionKey == "" {
			return fail(fmt.Errorf("需要目录"))
		}
		if strings.HasPrefix(target, "~/") {
			home, _ := os.UserHomeDir()
			target = filepath.Join(home, target[2:])
		}
		if target != "" {
			target, err = filepath.Abs(target)
		}
		if err == nil {
			raw, err = a.Request("POST", "/api/projects", map[string]string{"dir": target, "displayName": *name, "cloneUrl": *clone, "provisionKey": *provisionKey, "baseDir": *baseDir})
		}
	case "remove", "activity", "prefs":
		if target == "" {
			return fail(fmt.Errorf("需要 project ID"))
		}
		path := "/api/projects/" + url.PathEscape(target)
		switch sub {
		case "remove":
			raw, err = a.Request("DELETE", path, nil)
		case "activity":
			raw, err = a.Request("GET", path+"/activity", nil)
		case "prefs":
			patch := map[string]any{}
			fs.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "name":
					patch["displayName"] = *name
				case "agent":
					patch["defaultAgent"] = *agent
				case "base":
					patch["defaultBase"] = *base
				case "pinned":
					if *pinned == "true" {
						patch["pinned"] = true
					} else if *pinned == "false" {
						patch["pinned"] = false
					} else {
						err = fmt.Errorf("--pinned 必须为 true 或 false")
					}
				}
			})
			if err == nil {
				raw, err = a.Request("PATCH", path+"/prefs", patch)
			}
		}
	default:
		return fail(fmt.Errorf("未知 project 命令 %q", sub))
	}
	if err != nil {
		return fail(err)
	}
	if *asJSON {
		fmt.Println(string(raw))
	} else {
		var out bytes.Buffer
		if json.Indent(&out, raw, "", "  ") == nil {
			fmt.Println(out.String())
		} else {
			fmt.Println(string(raw))
		}
	}
	return 0
}
