package skill

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/tabwriter"

	clihelp "github.com/ybz21/Roami/internal/cli/help"
)

//go:embed builtin/roami/SKILL.md builtin/roami/references/*.md builtin/roami-world-mayor/SKILL.md
var builtinFS embed.FS

type builtinSkill struct {
	Name        string `json:"name"`
	Dir         string `json:"-"`
	File        string `json:"-"`
	Summary     string `json:"summary"`
	DefaultItem bool   `json:"default"`
}

var catalog = []builtinSkill{
	{Name: "roami", Dir: "builtin/roami", File: "builtin/roami/SKILL.md", Summary: "Roami CLI 完整使用、会话派活（fork 子会话 vs new 平级）与团队协作编排指南", DefaultItem: true},
	{Name: "roami-world-mayor", Dir: "builtin/roami-world-mayor", File: "builtin/roami-world-mayor/SKILL.md", Summary: "Roami World 3D 城市 AI 市长审美规划与 roami world CLI 操作指南", DefaultItem: true},
}

type targetSpec struct {
	ID          string
	DisplayName string
	Always      bool
	Resolve     func(env Environment) (skillsDir string, detected bool)
}

// Environment abstracts user home, env vars, and PATH lookup for deterministic tests.
type Environment struct {
	HomeDir  func() (string, error)
	Getenv   func(string) string
	LookPath func(string) (string, error)
	Out, Err io.Writer
}

func defaultEnv() Environment {
	return Environment{
		HomeDir:  os.UserHomeDir,
		Getenv:   os.Getenv,
		LookPath: exec.LookPath,
		Out:      os.Stdout,
		Err:      os.Stderr,
	}
}

func (e Environment) dirExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (e Environment) hasBinary(names ...string) bool {
	if e.LookPath == nil {
		return false
	}
	for _, name := range names {
		if _, err := e.LookPath(name); err == nil {
			return true
		}
	}
	return false
}

var mcodeProfileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func mcodeBaseDir(home string, env Environment) string {
	if dir := strings.TrimSpace(env.Getenv("MINIMAX_DATA_DIR")); filepath.IsAbs(dir) {
		return filepath.Clean(dir)
	}
	profile := strings.TrimSpace(env.Getenv("MINIMAX_PROFILE"))
	if profile == "" || profile == "default" {
		return filepath.Join(home, ".minimax")
	}
	if mcodeProfileName.MatchString(profile) && !strings.Contains(profile, "..") && !strings.HasSuffix(profile, ".") {
		return filepath.Join(home, ".minimax-"+profile)
	}
	return filepath.Join(home, ".minimax")
}

func envOrDefaultDir(env Environment, key, fallback string) string {
	if v := strings.TrimSpace(env.Getenv(key)); filepath.IsAbs(v) {
		return filepath.Clean(v)
	}
	return fallback
}

func targetSpecs() []targetSpec {
	return []targetSpec{
		{
			ID:          "local",
			DisplayName: "通用标准目录（Antigravity / Codex / Pi / OpenCode / mcode 等）",
			Always:      true,
			Resolve: func(env Environment) (string, bool) {
				home, err := env.HomeDir()
				if err != nil || home == "" {
					return "", false
				}
				return filepath.Join(home, ".agents", "skills"), true
			},
		},
		{
			ID:          "claude",
			DisplayName: "Claude Code",
			Resolve: func(env Environment) (string, bool) {
				home, err := env.HomeDir()
				if err != nil || home == "" {
					return "", false
				}
				base := envOrDefaultDir(env, "CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
				return filepath.Join(base, "skills"), env.dirExists(base) || env.hasBinary("claude")
			},
		},
		{
			ID:          "codex",
			DisplayName: "Codex",
			Resolve: func(env Environment) (string, bool) {
				home, err := env.HomeDir()
				if err != nil || home == "" {
					return "", false
				}
				base := envOrDefaultDir(env, "CODEX_HOME", filepath.Join(home, ".codex"))
				return filepath.Join(base, "skills"), env.dirExists(base) || env.hasBinary("codex")
			},
		},
		{
			ID:          "antigravity",
			DisplayName: "Antigravity (agy)",
			Resolve: func(env Environment) (string, bool) {
				home, err := env.HomeDir()
				if err != nil || home == "" {
					return "", false
				}
				geminiRoot := filepath.Join(home, ".gemini")
				return filepath.Join(geminiRoot, "config", "skills"), env.dirExists(geminiRoot) || env.hasBinary("agy")
			},
		},
		{
			ID:          "opencode",
			DisplayName: "OpenCode",
			Resolve: func(env Environment) (string, bool) {
				home, err := env.HomeDir()
				if err != nil || home == "" {
					return "", false
				}
				xdg := envOrDefaultDir(env, "XDG_CONFIG_HOME", filepath.Join(home, ".config"))
				base := filepath.Join(xdg, "opencode")
				detected := env.dirExists(base) || env.dirExists(filepath.Join(home, ".opencode")) || env.hasBinary("opencode")
				return filepath.Join(base, "skills"), detected
			},
		},
		{
			ID:          "pi",
			DisplayName: "Pi",
			Resolve: func(env Environment) (string, bool) {
				home, err := env.HomeDir()
				if err != nil || home == "" {
					return "", false
				}
				base := envOrDefaultDir(env, "PI_CODING_AGENT_DIR", filepath.Join(home, ".pi", "agent"))
				return filepath.Join(base, "skills"), env.dirExists(base) || env.hasBinary("pi")
			},
		},
		{
			ID:          "mcode",
			DisplayName: "MiniMax Code (mcode)",
			Resolve: func(env Environment) (string, bool) {
				home, err := env.HomeDir()
				if err != nil || home == "" {
					return "", false
				}
				base := mcodeBaseDir(home, env)
				return filepath.Join(base, "skills"), env.dirExists(base) || env.hasBinary("mcode", "minimax-code")
			},
		},
	}
}

func Run(args []string) int {
	return RunWithEnv(args, defaultEnv())
}

func RunWithEnv(args []string, env Environment) int {
	if env.Out == nil {
		env.Out = os.Stdout
	}
	if env.Err == nil {
		env.Err = os.Stderr
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_ = clihelp.GroupPage("skill").Render(env.Out)
		return 0
	}
	switch args[0] {
	case "ls", "list":
		return runList(args[1:], env)
	case "show":
		return runShow(args[1:], env)
	case "install":
		return runInstall(args[1:], env)
	default:
		fmt.Fprintf(env.Err, "未知命令 %q；使用 roami skill --help 查看命令\n", args[0])
		return 2
	}
}

func findSkill(name string) (builtinSkill, bool) {
	for _, item := range catalog {
		if item.Name == name {
			return item, true
		}
	}
	return builtinSkill{}, false
}

func readBuiltin(item builtinSkill) ([]byte, error) {
	return builtinFS.ReadFile(item.File)
}

func readBuiltinFiles(item builtinSkill) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := fs.WalkDir(builtinFS, item.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, rerr := builtinFS.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		rel := strings.TrimPrefix(path, item.Dir+"/")
		out[rel] = data
		return nil
	})
	return out, err
}

type targetStatus struct {
	ID          string            `json:"id"`
	DisplayName string            `json:"displayName"`
	Path        string            `json:"path"`
	Detected    bool              `json:"detected"`
	Skills      map[string]string `json:"skills"`
}

func inspectTarget(spec targetSpec, env Environment) (targetStatus, error) {
	dir, detected := spec.Resolve(env)
	status := targetStatus{
		ID:          spec.ID,
		DisplayName: spec.DisplayName,
		Path:        dir,
		Detected:    detected,
		Skills:      make(map[string]string, len(catalog)),
	}
	for _, item := range catalog {
		expected, err := readBuiltinFiles(item)
		if err != nil {
			return status, err
		}
		if dir == "" {
			status.Skills[item.Name] = "unavailable"
			continue
		}
		skillDir := filepath.Join(dir, item.Name)
		if _, err := os.Stat(skillDir); errors.Is(err, os.ErrNotExist) {
			status.Skills[item.Name] = "missing"
			continue
		}
		state := "installed"
		for rel, want := range expected {
			got, err := os.ReadFile(filepath.Join(skillDir, filepath.FromSlash(rel)))
			if err != nil || !bytes.Equal(got, want) {
				state = "outdated"
				break
			}
		}
		status.Skills[item.Name] = state
	}
	return status, nil
}

func runList(args []string, env Environment) int {
	fs := clihelp.NewCommandFlags("skill ls")
	fs.SetOutput(env.Err)
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(env.Err, "roami skill ls 不接受位置参数")
		return 2
	}
	var targets []targetStatus
	for _, spec := range targetSpecs() {
		st, err := inspectTarget(spec, env)
		if err != nil {
			fmt.Fprintln(env.Err, err)
			return 1
		}
		targets = append(targets, st)
	}
	if *asJSON {
		enc := json.NewEncoder(env.Out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{
			"skills":  catalog,
			"targets": targets,
		})
		return 0
	}
	w := tabwriter.NewWriter(env.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "内置 Skill\t默认安装\t说明")
	for _, item := range catalog {
		def := "-"
		if item.DefaultItem {
			def = "是"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", item.Name, def, item.Summary)
	}
	_ = w.Flush()
	fmt.Fprintln(env.Out)
	tw := tabwriter.NewWriter(env.Out, 0, 4, 2, ' ', 0)
	headers := make([]string, 0, len(catalog)+3)
	headers = append(headers, "目标", "已检测到")
	for _, item := range catalog {
		headers = append(headers, item.Name)
	}
	headers = append(headers, "目录")
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, t := range targets {
		det := "否"
		if t.Detected {
			det = "是"
		}
		cols := make([]string, 0, len(catalog)+3)
		cols = append(cols, t.ID, det)
		for _, item := range catalog {
			cols = append(cols, t.Skills[item.Name])
		}
		cols = append(cols, t.Path)
		fmt.Fprintln(tw, strings.Join(cols, "\t"))
	}
	_ = tw.Flush()
	return 0
}

func runShow(args []string, env Environment) int {
	fs := clihelp.NewCommandFlags("skill show")
	fs.SetOutput(env.Err)
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintln(env.Err, "roami skill show 最多接受一个 Skill 名称")
		return 2
	}
	name := "roami"
	if fs.NArg() == 1 {
		name = strings.TrimSpace(fs.Arg(0))
	}
	item, ok := findSkill(name)
	if !ok {
		fmt.Fprintf(env.Err, "未知内置 Skill %q；可用值：%s\n", name, availableSkillNames())
		return 2
	}
	data, err := readBuiltin(item)
	if err != nil {
		fmt.Fprintln(env.Err, err)
		return 1
	}
	_, _ = env.Out.Write(data)
	return 0
}

type installDestination struct {
	TargetID string
	RootDir  string
}

type installEntry struct {
	Skill  string `json:"skill"`
	Target string `json:"target"`
	Path   string `json:"path"`
	Status string `json:"status"`
}

func runInstall(args []string, env Environment) int {
	fs := clihelp.NewCommandFlags("skill install")
	fs.SetOutput(env.Err)
	targetFlag := fs.String("target", "", "安装目标：detected（默认）、all，或逗号分隔的 local,claude,codex,antigravity,opencode,pi,mcode")
	customDir := fs.String("dir", "", "安装到指定技能根目录（如项目内 .agents/skills）")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	selectedSkills, err := selectSkills(fs.Args())
	if err != nil {
		fmt.Fprintln(env.Err, err)
		return 2
	}
	destinations, err := resolveDestinations(strings.TrimSpace(*targetFlag), strings.TrimSpace(*customDir), env)
	if err != nil {
		fmt.Fprintln(env.Err, err)
		return 2
	}
	if len(destinations) == 0 {
		fmt.Fprintln(env.Err, "未找到可用的安装目录；请指定 --target all 或 --dir PATH")
		return 1
	}

	var results []installEntry
	for _, dst := range destinations {
		for _, item := range selectedSkills {
			files, rerr := readBuiltinFiles(item)
			if rerr != nil {
				fmt.Fprintln(env.Err, rerr)
				return 1
			}
			filePath, status, werr := writeSkillBundle(dst.RootDir, item.Name, files)
			if werr != nil {
				fmt.Fprintf(env.Err, "安装 %s 到 %s 失败：%v\n", item.Name, dst.RootDir, werr)
				return 1
			}
			results = append(results, installEntry{
				Skill:  item.Name,
				Target: dst.TargetID,
				Path:   filePath,
				Status: status,
			})
		}
	}

	if *asJSON {
		enc := json.NewEncoder(env.Out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(map[string]any{"installed": results})
		return 0
	}
	w := tabwriter.NewWriter(env.Out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "SKILL\t目标\t状态\t路径")
	for _, r := range results {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.Skill, r.Target, r.Status, r.Path)
	}
	_ = w.Flush()
	return 0
}

func selectSkills(names []string) ([]builtinSkill, error) {
	if len(names) == 0 {
		out := make([]builtinSkill, 0, len(catalog))
		for _, item := range catalog {
			if item.DefaultItem {
				out = append(out, item)
			}
		}
		if len(out) == 0 && len(catalog) > 0 {
			out = append(out, catalog[0])
		}
		return out, nil
	}
	seen := map[string]bool{}
	out := make([]builtinSkill, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if seen[name] {
			continue
		}
		item, ok := findSkill(name)
		if !ok {
			return nil, fmt.Errorf("未知内置 Skill %q；可用值：%s", name, availableSkillNames())
		}
		seen[name] = true
		out = append(out, item)
	}
	return out, nil
}

func resolveDestinations(targetFlag, customDir string, env Environment) ([]installDestination, error) {
	specs := targetSpecs()
	byID := make(map[string]targetSpec, len(specs))
	for _, s := range specs {
		byID[s.ID] = s
	}

	var out []installDestination
	seenPaths := map[string]bool{}
	add := func(id, dir string) {
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		if seenPaths[clean] {
			return
		}
		seenPaths[clean] = true
		out = append(out, installDestination{TargetID: id, RootDir: clean})
	}

	if customDir != "" {
		abs, err := filepath.Abs(customDir)
		if err != nil {
			return nil, fmt.Errorf("无效 --dir %q: %w", customDir, err)
		}
		add("custom", abs)
		if targetFlag == "" {
			return out, nil
		}
	}

	if targetFlag == "" || targetFlag == "detected" {
		for _, s := range specs {
			dir, detected := s.Resolve(env)
			if s.Always || detected {
				add(s.ID, dir)
			}
		}
		return out, nil
	}
	if targetFlag == "all" {
		for _, s := range specs {
			dir, _ := s.Resolve(env)
			add(s.ID, dir)
		}
		return out, nil
	}

	for _, part := range strings.Split(targetFlag, ",") {
		id := strings.ToLower(strings.TrimSpace(part))
		if id == "" {
			continue
		}
		if id == "all" {
			for _, s := range specs {
				dir, _ := s.Resolve(env)
				add(s.ID, dir)
			}
			continue
		}
		if id == "detected" {
			for _, s := range specs {
				dir, detected := s.Resolve(env)
				if s.Always || detected {
					add(s.ID, dir)
				}
			}
			continue
		}
		s, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("未知目标 %q；可用值：detected, all, %s", id, availableTargetIDs())
		}
		dir, _ := s.Resolve(env)
		if dir == "" {
			return nil, fmt.Errorf("无法解析目标 %q 的技能目录", id)
		}
		add(s.ID, dir)
	}
	return out, nil
}

func writeSkillBundle(rootDir, name string, files map[string][]byte) (string, string, error) {
	skillDir := filepath.Join(rootDir, name)
	existed := false
	if info, err := os.Lstat(skillDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", "", fmt.Errorf("%s 已存在且不是普通目录", skillDir)
		}
		existed = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		return "", "", err
	}
	relPaths := make([]string, 0, len(files))
	for rel := range files {
		relPaths = append(relPaths, rel)
	}
	sort.Strings(relPaths)
	changed := false
	for _, rel := range relPaths {
		data := files[rel]
		dest := filepath.Join(skillDir, filepath.FromSlash(rel))
		parent := filepath.Dir(dest)
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return "", "", err
		}
		if info, err := os.Lstat(dest); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return "", "", fmt.Errorf("%s 已存在且不是普通文件", dest)
			}
			existing, rerr := os.ReadFile(dest)
			if rerr != nil {
				return "", "", rerr
			}
			if bytes.Equal(existing, data) {
				continue
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", "", err
		}
		tmp, err := os.CreateTemp(parent, ".skill-file.*")
		if err != nil {
			return "", "", err
		}
		tmpPath := tmp.Name()
		if _, err := tmp.Write(data); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return "", "", err
		}
		if err := tmp.Chmod(0o644); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
			return "", "", err
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tmpPath)
			return "", "", err
		}
		if err := os.Rename(tmpPath, dest); err != nil {
			_ = os.Remove(tmpPath)
			return "", "", err
		}
		changed = true
	}
	entryPath := filepath.Join(skillDir, "SKILL.md")
	if !existed {
		return entryPath, "installed", nil
	}
	if changed {
		return entryPath, "updated", nil
	}
	return entryPath, "unchanged", nil
}

func availableSkillNames() string {
	names := make([]string, len(catalog))
	for i, item := range catalog {
		names[i] = item.Name
	}
	return strings.Join(names, ", ")
}

func availableTargetIDs() string {
	specs := targetSpecs()
	ids := make([]string, len(specs))
	for i, s := range specs {
		ids[i] = s.ID
	}
	return strings.Join(ids, ", ")
}
