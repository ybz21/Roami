package runtime

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	metadb "github.com/ybz21/Roami/internal/storage"
)

type Runtime struct {
	Context    context.Context
	Output     io.Writer
	HomeDir    string
	DataDir    string
	LogsDir    string
	GroupsDir  string
	MetaDir    string
	EnvFile    string
	Now        func() time.Time
	inputFence map[string]bool
}

func New() Runtime { return newRuntime(true) }

// NewReadOnly resolves runtime paths without adopting a legacy home.
func NewReadOnly() Runtime { return newRuntime(false) }

func newRuntime(migrate bool) Runtime {
	BridgeEnvAliases() // ROAMI_* 与 ROAM_* 互为别名（改名前写好的脚本继续有效）
	home, _ := os.UserHomeDir()
	// Roami 主目录 ~/.roami（数据/配置根）。优先 ROAMI_HOME，兼容旧 ROAM_HOME / TTMUX_HOME。
	homeDir := envOr("ROAMI_HOME", envOr("ROAM_HOME", envOr("TTMUX_HOME", filepath.Join(home, ".roami"))))
	if migrate {
		MigrateLegacyHome(homeDir)
	}
	// 运行时数据默认与主目录同根；可用 ROAM_DATA 覆盖（兼容旧 TTMUX_DATA）。
	dataDir := envOr("ROAMI_DATA", envOr("ROAM_DATA", envOr("TTMUX_DATA", homeDir)))
	if paths, e := metadb.ResolvePaths(homeDir, dataDir); e == nil {
		homeDir, dataDir = paths.Home, paths.Data
	}
	return Runtime{
		HomeDir:   homeDir,
		DataDir:   dataDir,
		LogsDir:   filepath.Join(dataDir, "logs"),
		GroupsDir: filepath.Join(dataDir, "groups"),
		MetaDir:   filepath.Join(dataDir, "meta"),
		EnvFile:   filepath.Join(dataDir, "env"),
		Now:       time.Now,
	}
}

// MigrateLegacyHome 首次启动时把旧目录并入 Roami 主目录（默认 ~/.roami）：
//   - ~/.roam → ~/.roami（改名 Roami 之前的主目录）
//   - ~/.ttmux → ~/.roami（更早那次改名之前的）
//   - ~/.local/share/ttmux/* → ~/.roami（旧运行时数据：logs/groups/meta/env/agents/tls…）
//
// 幂等：目标已存在即跳过。设置了任一自定义路径（ROAMI_/ROAM_/TTMUX_ 的 HOME/DATA）时不迁移。
func MigrateLegacyHome(roamHome string) {
	for _, k := range []string{"ROAMI_HOME", "ROAM_HOME", "TTMUX_HOME", "ROAMI_DATA", "ROAM_DATA", "TTMUX_DATA"} {
		if os.Getenv(k) != "" {
			return
		}
	}
	if _, err := os.Stat(roamHome); err == nil {
		return // 已迁移
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	// 按「新到旧」找一份还在的：先 ~/.roam，再 ~/.ttmux。整体改名，数据一个字节都不动。
	for _, legacy := range []string{filepath.Join(home, ".roam"), filepath.Join(home, ".ttmux")} {
		if !dirExists(legacy) {
			continue
		}
		if err := os.Rename(legacy, roamHome); err != nil {
			return
		}
		break
	}
	// 合并旧运行时数据目录的各子项（不覆盖已存在的目标）。
	legacyData := filepath.Join(home, ".local", "share", "ttmux")
	entries, err := os.ReadDir(legacyData)
	if err != nil {
		return
	}
	_ = os.MkdirAll(roamHome, 0o755)
	for _, e := range entries {
		dst := filepath.Join(roamHome, e.Name())
		if _, err := os.Stat(dst); err == nil {
			continue
		}
		_ = os.Rename(filepath.Join(legacyData, e.Name()), dst)
	}
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// Version is the Roami session CLI version reported by the Go binary.
const Version = "0.4.1-go"

func (r Runtime) EnsureDirs() error {
	for _, dir := range []string{r.LogsDir, r.GroupsDir, r.MetaDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// SanitizeLabel removes tabs and newlines from a display label.
func SanitizeLabel(label string) string {
	return strings.TrimSpace(strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(label))
}

// EnvValue 读一个全局配置项：**进程环境变量优先**，然后才是 env 文件。
func (r Runtime) EnvValue(key string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	for _, line := range r.EnvPairs() {
		if k, v, ok := strings.Cut(line, "="); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// EnvPairs reads the global env file as KEY=VALUE lines (comments/blanks skipped).
func (r Runtime) EnvPairs() []string {
	b, err := os.ReadFile(r.EnvFile)
	if err != nil {
		return nil
	}
	var lines []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

func (r Runtime) GroupFile(name string) string {
	return filepath.Join(r.GroupsDir, name+".group")
}

func (r Runtime) TaskMetaDir(name string) string {
	return filepath.Join(r.MetaDir, name)
}

func (r Runtime) TaskType(name string) string {
	b, err := os.ReadFile(filepath.Join(r.TaskMetaDir(name), "type.txt"))
	if err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b))
	}
	return "cmd"
}

func (r Runtime) TaskDesc(name string) string {
	if b, err := os.ReadFile(filepath.Join(r.TaskMetaDir(name), "desc.txt")); err == nil {
		return strings.TrimSpace(string(b))
	}
	if b, err := os.ReadFile(filepath.Join(r.DataDir, "agents", name, "task.txt")); err == nil {
		return strings.TrimSpace(string(b))
	}
	return ""
}

// TaskDescRaw returns the task description without trimming.
func (r Runtime) TaskDescRaw(name string) string {
	if b, err := os.ReadFile(filepath.Join(r.TaskMetaDir(name), "desc.txt")); err == nil {
		return string(b)
	}
	if b, err := os.ReadFile(filepath.Join(r.DataDir, "agents", name, "task.txt")); err == nil {
		return string(b)
	}
	return ""
}

// TaskLabel returns the recorded display label for a task session, falling back to its ID.
func (r Runtime) TaskLabel(sess string) string {
	if b, err := os.ReadFile(filepath.Join(r.TaskMetaDir(sess), "label.txt")); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			return s
		}
	}
	return sess
}

func (r Runtime) GroupExists(group string) bool {
	_, err := os.Stat(r.GroupFile(group))
	return err == nil
}

func (r Runtime) GroupAddSession(group, session string) error {
	f, err := os.OpenFile(r.GroupFile(group), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(session + "\n")
	return err
}

func (r Runtime) LogFile(sess string) string {
	return filepath.Join(r.LogsDir, sess+".log")
}

// WriteTaskMeta records type/desc/workdir/started/label for a task session.
func (r Runtime) WriteTaskMeta(sess, taskType, desc, workdir, label string) error {
	dir := r.TaskMetaDir(sess)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	now := r.Now
	if now == nil {
		now = time.Now
	}
	writes := map[string]string{
		"type.txt":    taskType + "\n",
		"desc.txt":    desc + "\n",
		"workdir.txt": workdir + "\n",
		"label.txt":   label + "\n",
		"started.txt": now().Format("2006-01-02 15:04:05") + "\n",
	}
	for name, content := range writes {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (r Runtime) CleanTaskMeta(sess string) {
	_ = os.RemoveAll(r.TaskMetaDir(sess))
	_ = os.RemoveAll(filepath.Join(r.DataDir, "agents", sess))
}

func (r Runtime) GroupSessions(group string) ([]string, error) {
	b, err := os.ReadFile(r.GroupFile(group))
	if err != nil {
		return nil, err
	}
	var sessions []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			sessions = append(sessions, line)
		}
	}
	return sessions, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
