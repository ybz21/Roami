// Package api serves the HTTP API.
package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	"github.com/ybz21/Roami/internal/api/command"
	"github.com/ybz21/Roami/internal/api/projects"
	"github.com/ybz21/Roami/internal/api/race"
	"github.com/ybz21/Roami/internal/api/sessions"
	app "github.com/ybz21/Roami/internal/cli"
	"github.com/ybz21/Roami/internal/metadb"
	"github.com/ybz21/Roami/internal/okr"
	"github.com/ybz21/Roami/internal/project"
	"github.com/ybz21/Roami/internal/search"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionlifecycle "github.com/ybz21/Roami/internal/session/lifecycle"
	"github.com/ybz21/Roami/internal/worktree"
)

type API struct {
	projectList       projects.ListCache
	sessionState      sessions.State
	Lifecycle         *sessionlifecycle.Store
	AgentVerification *AgentVerificationStore
	AgentProviders    *agentproviders.Store
	GitFootprints     *GitFootprintStore
	Footprints        *AIFootprintStore
	Journal           *DailyJournalStore
	CLI               command.Runner
	WT                *worktree.Service // Worktree 领域服务（独占 git worktree 操作）
	BrowserHome       string            // 浏览器导航起始页地址（供前端设为默认主页）
	Speech            *SpeechStore      // 语音识别(ASR)配置 + 转录
	Prefs             *PreferencesStore // 用户偏好（主题/语言/Agent 命令等）
	Workspace         *WorkspaceStore
	Push              *PushStore
	Inbox             *InboxStore
	Live              sessions.LiveState
	Events            EventHub
	Races             *race.Store       // 竞赛（W5/W6）业务数据模型
	Projects          *project.Store    // 项目（08）：knownRepos 弱台账 + UI 偏好
	ProjectOKR        *okr.Store        // 项目目标与观测证据
	FileIndex         *search.FileIndex // 全局搜索（⌘K）的项目文件名索引，见 search.go
	Meta              *metadb.DB        // 台账库直连；降级时各 store 自动退回 JSON
	projectOKRGitHub  okr.GitHub
	NativeBackend     sessionbackend.SessionBackend
}

func New(browserHome, dataDir string) *API {
	return newAPI(app.SessionClient{}, metadb.Open(), browserHome, dataDir)
}

func newAPI(cli command.Runner, meta *metadb.DB, browserHome, dataDir string) *API {
	// 三个 store 都从库里读到数据之后，才把旧 JSON 退休——顺序反了会让后端
	// 下一次 save() 原地复活一个新 JSON，跟库分叉。
	defer func() {
		if meta.OK() {
			metadb.RetireLegacyFiles(dataDir)
		}
	}()
	projectStore := project.NewStore(dataDir, meta)
	var lifecycle *sessionlifecycle.Store
	if meta.OK() {
		lifecycle = sessionlifecycle.New(meta, meta.Info().Path)
	}
	a := &API{GitFootprints: NewGitFootprintStore(dataDir), Footprints: NewAIFootprintStore(dataDir), Journal: NewDailyJournalStore(dataDir), CLI: cli, WT: worktree.New(dataDir, meta), BrowserHome: browserHome,
		Speech: NewSpeechStore(dataDir), AgentProviders: agentproviders.NewStore(dataDir),
		AgentVerification: NewAgentVerificationStore(dataDir), Prefs: NewPreferencesStore(dataDir), Workspace: NewWorkspaceStore(dataDir), Races: race.NewStore(dataDir, meta),
		Push: NewPushStore(dataDir), Inbox: NewInboxStore(dataDir, func() *sql.DB {
			if meta.OK() {
				return meta.SQL()
			}
			return nil
		}),
		Projects: projectStore, ProjectOKR: projects.OpenProjectOKR(dataDir, projectStore), FileIndex: search.NewFileIndex(), Meta: meta, Lifecycle: lifecycle,
		sessionState: sessions.NewState()}
	a.WT.SetNativeSessionSource(func(ctx context.Context) []sessionbackend.SessionSummary {
		return a.sessionsRoutes().ListNativeSummaries(ctx)
	})
	a.WT.SetListInvalidation(a.projectList.Invalidate)
	_ = a.AgentProviders.MigrateLegacyMCode(context.Background())
	return a
}

func (a *API) Me(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"authed": true, "browserHome": a.BrowserHome}})
}

// Info 透传 roami session info，并补一个 metaDb 字段说明台账走的是库还是降级的 JSON。
// **只增字段不改既有字段**，前端不用动；降级时用户能在界面上看见原因，
// 而不是「项目卡为什么没有历史」查不出所以然。
func (a *API) Info(c *gin.Context) {
	out, err := a.CLI.Run("info", "--json")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "COMMAND_FAILED", "message": command.StripANSI(out)}})
		return
	}
	var payload map[string]any
	if json.Unmarshal([]byte(out), &payload) != nil {
		c.Data(http.StatusOK, "application/json", []byte(out))
		return
	}
	meta := gin.H{"mode": string(a.Meta.Mode())}
	if a.Meta.OK() {
		meta["schemaVersion"] = a.Meta.Info().Version
		meta["path"] = a.Meta.Info().Path
	} else if why := a.Meta.Why(); why != "" {
		meta["error"] = why
	}
	payload["metaDb"] = meta
	c.JSON(http.StatusOK, payload)
}

type legacyMetaReader struct {
	meta *metadb.DB
}

func (r legacyMetaReader) OK() bool { return r.meta.OK() }

func (r legacyMetaReader) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return r.meta.SQL().QueryContext(ctx, query, args...)
}

func (r legacyMetaReader) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return r.meta.SQL().QueryRowContext(ctx, query, args...)
}

func (r legacyMetaReader) DBPath() string { return r.meta.Info().Path }
