// roami-web — Roami 的 Web 控制台后端入口。
// 读取 ~/.roami/config.yaml（缺失则由内嵌模板生成）→ 叠加 flag → 组装 server.Config → 启动 Gin。
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/cli/help"
	"github.com/ybz21/Roami/internal/cli/instance"
	plugincmd "github.com/ybz21/Roami/internal/cli/plugin"
	"github.com/ybz21/Roami/internal/cli/session"
	"github.com/ybz21/Roami/internal/cluster/node"
	"github.com/ybz21/Roami/internal/embedded"
	"github.com/ybz21/Roami/internal/remote/browser"
	"github.com/ybz21/Roami/internal/server"
	"github.com/ybz21/Roami/internal/server/config"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	"github.com/ybz21/Roami/internal/webui"
)

func runServer() {
	configFlag := flag.String("config", "", "配置文件路径（覆盖 ROAMI_CONFIG / ~/.roami/config.yaml）")
	addrFlag := flag.String("addr", "", "监听地址，如 0.0.0.0:13579（覆盖配置里的 web.bind）")
	webFlag := flag.String("web", "", "前端构建产物目录 frontend/dist（覆盖自动探测；留空用内嵌前端）")
	allowNoWebFlag := flag.Bool("allow-no-web", false, "允许在缺少前端构建产物时仅启动 API 服务（调试用）")
	tlsFlag := flag.Bool("tls", false, "强制启用自签 HTTPS（覆盖配置里的 web.tls=false）")
	tlsCertFlag := flag.String("tls-cert", "", "TLS 证书路径（缺省 <home>/tls/cert.pem，缺失则自动生成）")
	tlsKeyFlag := flag.String("tls-key", "", "TLS 私钥路径（缺省 <home>/tls/key.pem，缺失则自动生成）")
	unixSocketFlag := flag.String("unix-socket", "", "监听 Unix Domain Socket 路径（覆盖 ROAMI_UNIX_SOCKET；启用时自动关闭 TLS/P2P）")
	trustProxyTokenFileFlag := flag.String("trust-proxy-token-file", "", "受信任反向代理共享令牌文件路径（覆盖 ROAMI_TRUST_PROXY_TOKEN_FILE）")
	basePathFlag := flag.String("base-path", "", "反向代理子路径前缀，如 /roami（覆盖 ROAMI_BASE_PATH）")
	flag.Usage = help.PrintServerHelp
	flag.Parse()

	// 迁移旧数据目录（~/.roam、~/.ttmux、~/.local/share/ttmux → ~/.roami），随后加载配置。
	migrateLegacyHome()
	cfgPath := *configFlag
	if cfgPath == "" {
		cfgPath = config.ResolvePath()
	}
	_ = os.Setenv("ROAMI_CONFIG", cfgPath)
	conf, err := config.Load(cfgPath)
	if err != nil {
		log.Fatalf("读取配置失败(%s): %v", cfgPath, err)
	}

	if conf.Cluster.Mode != "hub" {
		release, e := instance.Lease()
		if e != nil {
			log.Fatal(e)
		}
		defer release()
	}
	bin, err := os.Executable()
	if err == nil {
		bin, err = filepath.EvalSymlinks(bin)
	}
	if err != nil {
		log.Fatal(err)
	}
	bind := firstNonEmpty(*addrFlag, conf.Web.Bind)
	// 前端目录：显式 -web / 环境变量 > 磁盘探测（开发）> 内嵌产物解压（单一二进制发行）。
	// 缺少有效前端产物时默认拒绝启动，防止误部署未内嵌前端的裸二进制。
	fdir, err := resolveFrontendDir(
		firstNonEmpty(*webFlag, envOr("ROAMI_WEB_FRONTEND", os.Getenv("TTMUX_WEB_FRONTEND"))),
		instance.DataDir(),
		*allowNoWebFlag,
		frontendDir,
		webui.Ensure,
	)
	if err != nil {
		log.Fatal(err)
	}

	// 登录口令来自配置（明文）。为空表示未设置 → 前端进入首次设置流程，此处不再随机生成。
	pw := conf.Web.Password
	if pw == "" {
		log.Printf("⚠ 未设置登录口令，请首次打开网页时在界面上设置（也可编辑 %s 的 web.password）", cfgPath)
	}

	// 两步验证：初始种子来自配置 web.totp_secret（two_fa=off 可临时关闭）；
	// 之后可在控制台「系统配置」里开启/关闭，状态持久化到 totp.json（以文件为准）。
	totp := conf.ResolvedTOTPSecret()

	// TLS：配置 web.tls 或 -tls 真值开启。证书缺失则就地生成自签证书（SAN 覆盖本机 IP + 配置的 tls_san）。
	unixSocket := strings.TrimSpace(firstNonEmpty(*unixSocketFlag, os.Getenv("ROAMI_UNIX_SOCKET")))
	trustProxyTokenFile := strings.TrimSpace(firstNonEmpty(*trustProxyTokenFileFlag, os.Getenv("ROAMI_TRUST_PROXY_TOKEN_FILE")))
	basePath := server.NormalizeBasePath(firstNonEmpty(*basePathFlag, os.Getenv("ROAMI_BASE_PATH")))
	tlsOn := (conf.Web.TLS || *tlsFlag) && unixSocket == ""
	certPath := instance.TLSCertPath(*tlsCertFlag)
	keyPath := firstNonEmpty(*tlsKeyFlag, envOr("ROAM_WEB_TLS_KEY", envOr("TTMUX_WEB_TLS_KEY", "")), filepath.Join(instance.DataDir(), "tls", "key.pem"))
	// 「下载证书」端点下发的是根 CA（手机装它），而非服务器叶子证书。
	caCertPath := instance.TLSCAPath(certPath)
	scheme := "http"
	if tlsOn {
		scheme = "https"
	}

	// 导航起始页挂在本服务的公开路由 /home 上（免登录，供被投屏的 Chrome 当默认主页）。
	// Chrome 与本服务同机，统一用回环地址访问（绑定即便是 0.0.0.0 也走 127.0.0.1）。
	port := "13579"
	if _, p, err := net.SplitHostPort(bind); err == nil && p != "" {
		port = p
	}
	homeURL := scheme + "://127.0.0.1:" + port + "/home"

	cfg := server.Config{
		LogsDir:     logsDir(),
		FrontendDir: fdir,
		BrowserHome: homeURL,
		DataDir:     instance.DataDir(),
		TLSCertPath: tlsCertPathIf(tlsOn, caCertPath),
		Password:    pw,
		TOTPSecret:  totp,
		TOTPState:   filepath.Join(instance.DataDir(), "totp.json"),
		LockAfter:   conf.Web.LockAfter,
		LockSecs:    conf.Web.LockSecs,
		SavePassword: func(newPW string) error {
			return config.SavePassword(cfgPath, newPW)
		},
		Version:       version,
		P2PEnabled:    conf.Web.P2PEnabled && unixSocket == "",
		P2PICEServers: conf.Web.P2PICEServers,
		P2PUDPPort:    conf.Web.P2PUDPPort,
		P2PUPnP:       conf.Web.P2PUPnP && unixSocket == "",
		P2PMDNS:       conf.Web.P2PMDNS && unixSocket == "",
		ConfigPath:    cfgPath,
		Cluster:       conf.Cluster,
		SDK:           conf.SDK,
		Bind:          bind,
		TLSEnabled:    tlsOn,
		BasePath:      basePath,
	}

	// 诊断口：默认不开，ROAM_PPROF=127.0.0.1:6060 才起（只绑回环，见 pprof.go）
	if a := os.Getenv("ROAM_PPROF"); a != "" {
		startPprof(a)
	}

	// 横向扩展模式分流（见 docs/design/cluster/architecture.html §1/§3）：
	//   - cloud：中心，只做路由 + 注册表 + 控制台，不构造业务 runtime；
	//   - standard（默认）：现在的单机 Roami；若配了 cluster.broker，则额外出站注册进云端。
	// standard 下**本机监听口照常对外**——上云和局域网直连是两条并行的入口，不是二选一。
	var r *gin.Engine
	stopBrowserRecovery := func() {}
	stopAgent := func() {}
	stopLogCleanup := func() {}
	if conf.Cluster.Mode == "hub" {
		log.Printf("以「中心」模式启动（只做入口 + 机器注册表 + 控制台，不跑本机业务）")
		r = server.NewHub(cfg)
	} else {
		// 隧道客户端先建出来（哪怕不启动）：设置页要靠它报接入状态。
		var cl *node.Client
		if conf.Cluster.Hub != "" {
			cl = &node.Client{
				Hub:      conf.Cluster.Hub,
				Token:    conf.Cluster.Token,
				Name:     conf.Cluster.Name,
				Group:    conf.Cluster.Group,
				Insecure: conf.Cluster.Insecure,
				Version:  version,
				CredPath: filepath.Join(instance.DataDir(), "cluster", "node.json"),
			}
		}
		cfg.NodeClient = cl
		if sessionipc.ResolveTerminalBinary(bin) == "" {
			if termBin := embedded.EnsureTermBinary(instance.DataDir()); termBin != "" {
				_ = os.Setenv("ROAMI_TERM_BIN", termBin)
			}
		}
		nativeBackend, stopNative := session.ConnectNativeTerminal(bin, instance.DataDir())
		cfg.NativeSessionBackend = nativeBackend
		defer stopNative()
		stopAgent, err = agentBuild.StartSupervisor()
		if err != nil {
			log.Printf("智能体服务不可用: %v", err)
			if _, bundled := os.Stat(filepath.Join(filepath.Dir(bin), "..", "manifest.json")); bundled == nil {
				log.Fatal("完整安装包的智能体服务启动失败")
			}
		}
		defer stopAgent()
		r = server.New(cfg)
		stopLogCleanup = session.StartTerminalLogCleanup(conf.Storage, nativeBackend)
		defer stopLogCleanup()
		if unixSocket == "" {
			stopBrowserRecovery = browser.StartRecovery(context.Background())
		}
		go plugincmd.MaintainDaemon(context.Background(), bin, 15*time.Second)
		if cl != nil {
			cl.Handler = r // 业务 Handler 不变，隧道请求经内部主体放行本地鉴权
			cl.Stats = nodeStats(nativeBackend)
			go cl.Run(context.Background())
			log.Printf("这台机器：出站接入中心 %s（局域网直连口 %s 照常可用）", conf.Cluster.Hub, bind)
		}
	}

	defer server.Close(r)
	tlsErrors := &tlsHandshakeLog{sink: log.Default(), window: 30 * time.Second}
	// 退出时回收本进程拉起的 Chrome（含其子进程组），避免泄漏孤儿进程
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		tlsErrors.stopSummarizing()
		server.Close(r)
		stopLogCleanup()
		stopBrowserRecovery()
		stopAgent()
		browser.Shutdown()
		os.Exit(0)
	}()

	if unixSocket != "" {
		if info, err := os.Lstat(unixSocket); err == nil {
			if info.Mode()&os.ModeSymlink != 0 || info.Mode()&os.ModeSocket == 0 {
				log.Fatalf("unix socket 路径已被非 socket 文件占用: %s", unixSocket)
			}
			_ = os.Remove(unixSocket)
		}
		if err := os.MkdirAll(filepath.Dir(unixSocket), 0o700); err != nil {
			log.Fatalf("创建 unix socket 目录失败: %v", err)
		}
		ln, err := net.Listen("unix", unixSocket)
		if err != nil {
			log.Fatalf("监听 unix socket 失败(%s): %v", unixSocket, err)
		}
		defer func() {
			_ = ln.Close()
			_ = os.Remove(unixSocket)
		}()
		_ = os.Chmod(unixSocket, 0o600)
		handler, err := server.WrapHandler(r, basePath, trustProxyTokenFile)
		if err != nil {
			log.Fatalf("初始化代理鉴权中间件失败: %v", err)
		}
		log.Printf("Roami Web 监听 unix://%s  (CLI=%s, base=%q)", unixSocket, bin, basePath)
		srv := &http.Server{Handler: handler}
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
		return
	}
	if tlsOn {
		gen, err := ensureSelfSignedCert(certPath, keyPath, conf.Web.TLSSAN)
		if err != nil {
			log.Fatalf("生成/读取自签 TLS 证书失败: %v", err)
		}
		if gen {
			log.Printf("已生成自签 TLS 证书: %s", certPath)
		}
		log.Printf("Roami Web 监听 https://%s  (CLI=%s；自签证书：桌面/安卓首访点「继续前往」即可，iPhone 要收推送须先装 /cert.crt 并信任；明文 http 会自动跳转)", bind, bin)
		// 不用 r.RunTLS：它只认 TLS 握手，地址栏少打个 s 就是一句
		// "Client sent an HTTP request to an HTTPS server."（HTTP 400），
		// 用户看不出该怎么办。见 tlsredirect.go。
		if err := serveTLSWithRedirect(r, bind, certPath, keyPath, tlsErrors); err != nil {
			log.Fatal(err)
		}
		return
	}
	handler, err := server.WrapHandler(r, basePath, trustProxyTokenFile)
	if err != nil {
		log.Fatalf("初始化代理鉴权中间件失败: %v", err)
	}
	log.Printf("Roami Web 监听 http://%s  (CLI=%s, base=%q)", bind, bin, basePath)
	if err := (&http.Server{Addr: bind, Handler: handler}).ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// tlsCertPathIf 仅在 TLS 开启时返回证书路径，供「下载证书」端点下发；关闭时返回空（端点 404）。
func tlsCertPathIf(on bool, path string) string {
	if on {
		return path
	}
	return ""
}

func logsDir() string { return filepath.Join(instance.DataDir(), "logs") }

// migrateLegacyHome 首次启动时把旧目录迁移到 ~/.roami：
//   - ~/.roam → ~/.roami（改名 Roami 之前的主目录）
//   - ~/.ttmux → ~/.roami（更早那次改名之前的）
//   - ~/.local/share/ttmux 里的 tls/、totp.json → ~/.roami（旧后端数据目录）
//
// 仅在目标不存在时迁移，且尊重自定义路径（ROAMI_/ROAM_ 的 HOME/DATA）（此时不动）。
// 整体 rename：数据一个字节都不动，Linux 上已打开的 fd 跟着 inode 走，
// 正在跑的 plugind 不会因为这次改名断掉。
func migrateLegacyHome() {
	for _, k := range []string{"ROAMI_HOME", "ROAM_HOME", "TTMUX_HOME"} {
		if os.Getenv(k) != "" {
			return
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	roam := filepath.Join(home, ".roami")
	if _, err := os.Stat(roam); err == nil {
		return // 已存在，视为已迁移
	}
	for _, legacyHome := range []string{filepath.Join(home, ".roam"), filepath.Join(home, ".ttmux")} {
		st, err := os.Stat(legacyHome)
		if err != nil || !st.IsDir() {
			continue
		}
		if err := os.Rename(legacyHome, roam); err != nil {
			log.Printf("⚠ 迁移 %s → %s 失败: %v", legacyHome, roam, err)
			return
		}
		log.Printf("已迁移旧目录 %s → %s", legacyHome, roam)
		break
	}
	// 旧运行时数据目录 ~/.local/share/ttmux/*（tls/totp.json/logs/groups/meta/env/agents…）
	// 并入 ~/.roami（不覆盖已存在的目标）。
	legacyData := filepath.Join(home, ".local", "share", "ttmux")
	entries, err := os.ReadDir(legacyData)
	if err != nil {
		return
	}
	_ = os.MkdirAll(roam, 0o700)
	for _, e := range entries {
		dst := filepath.Join(roam, e.Name())
		if _, err := os.Stat(dst); err == nil {
			continue // 目标已存在，不覆盖
		}
		_ = os.Rename(filepath.Join(legacyData, e.Name()), dst)
	}
}

func hasIndexHTML(dir string) bool {
	if dir == "" {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, "index.html"))
	return err == nil && !st.IsDir()
}

func resolveFrontendDir(explicit, dataDir string, allowNoWeb bool, probeDisk func() string, ensureEmbedded func(string) string) (string, error) {
	if explicit != "" {
		if hasIndexHTML(explicit) {
			return explicit, nil
		}
		return "", fmt.Errorf("前端目录缺少 index.html: %s", explicit)
	}
	if probeDisk != nil {
		if d := probeDisk(); hasIndexHTML(d) {
			return d, nil
		}
	}
	if ensureEmbedded != nil {
		if d := ensureEmbedded(dataDir); hasIndexHTML(d) {
			return d, nil
		}
	}
	if allowNoWeb {
		return "", nil
	}
	return "", fmt.Errorf("未找到前端构建产物（既未找到 frontend/dist，当前二进制也未内嵌 WebUI）；请使用 scripts/build/build-roami.sh 构建自包含二进制，或通过 -web 指定 frontend/dist（纯 API 调试请加 -allow-no-web）")
}

// frontendDir 在可执行文件与工作目录附近探测前端构建产物目录（frontend/dist）。
func frontendDir() string {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(base, "..", "frontend", "dist"), // backend/ 下的二进制 → ../frontend/dist
			filepath.Join(base, "frontend", "dist"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "frontend", "dist"),
			filepath.Join(cwd, "..", "frontend", "dist"),
		)
	}
	for _, d := range candidates {
		if hasIndexHTML(d) {
			return d
		}
	}
	return ""
}

// nodeStats reports live native sessions and Linux load for cluster heartbeats.
func nodeStats(backend sessionbackend.SessionBackend) func() (int, float64) {
	return func() (int, float64) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		rows, err := backend.List(ctx)
		cancel()
		n := 0
		if err == nil {
			for _, row := range rows {
				if row.Status == sessionbackend.StatusAlive {
					n++
				}
			}
		}
		load := 0.0
		if b, err := os.ReadFile("/proc/loadavg"); err == nil {
			if f, err := strconv.ParseFloat(strings.Fields(string(b))[0], 64); err == nil {
				load = f
			}
		}
		return n, load
	}
}
