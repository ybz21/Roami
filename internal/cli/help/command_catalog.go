package help

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
)

type commandGuide struct {
	summary, syntax, example, options string
	notes                             []string
}

var commandGuides = map[string]commandGuide{
	"cron status":                        {"查看内置调度器及下次触发", "[--json]", "roami cron status --json", "json", nil},
	"cron ls":                            {"列出定时任务（别名 list）", "[--json]", "roami cron ls", "json", nil},
	"cron add":                           {"创建或更新定时任务", "--name NAME --cron EXPR [--tz IANA] [--action agent|exec] [--provider NAME] [--prompt TEXT] [--workdir PATH] [--interactive] [--command SHELL] [--notify] [--artifact PATH] [--disabled] [--json]", "roami cron add --name daily --cron '0 9 * * *' --action exec --command 'date'", "name cron tz action provider prompt workdir interactive command notify artifact disabled json", nil},
	"cron rm":                            {"删除任务和运行记录（别名 remove）", "NAME [--json]", "roami cron rm daily", "json", nil},
	"cron enable":                        {"启用任务并推进过期排期", "NAME [--json]", "roami cron enable daily", "json", nil},
	"cron disable":                       {"停用任务", "NAME [--json]", "roami cron disable daily", "json", nil},
	"cron run":                           {"立即运行一次，保留排期", "NAME [--json]", "roami cron run daily --json", "json", nil},
	"cron runs":                          {"查看任务运行记录", "NAME [--limit N] [--json]", "roami cron runs daily --limit 10", "limit json", nil},
	"cron preview":                       {"预览接下来的触发时间", "EXPR [--tz IANA] [--count N] [--json]", "roami cron preview '0 9 * * *' --tz Asia/Shanghai", "tz count json", nil},
	"cron tick":                          {"立即巡检到期任务", "[--names A,B] [--json]", "roami cron tick --names daily,weekly", "names json", nil},
	"okr show":                           {"读取当前项目的 O / KR / 指标定义与当前最新观测值", "[--project ID] [--server URL] [--json]", "roami okr show --json", "project server json", nil},
	"okr metric read":                    {"读取看板确认指标历史序列", "[--project ID] [--metric ID] [--days N] [--server URL] [--json]", "roami okr metric read --days 14 --json", "project metric days server json", nil},
	"okr metric record":                  {"写入一条确认指标观测并立即刷新看板", "[--project ID] --metric ID --value NUM [--date YYYY-MM-DD] [--evidence REL_PATH] [--note TEXT] [--server URL] [--json]", "roami okr metric record --metric stars --value 128 --evidence materials/github.json", "project metric value date evidence note server json", nil},
	"okr update":                         {"读取本地 okr.json 并同步保存到宿主", "[--project ID] --file PATH [--server URL] [--json]", "roami okr update --file .roami/okr/okr.json", "project file server json", nil},
	"world state":                        {"查看城市资金、声望、等级、已解锁片区与版本号", "[--server URL] [--json]", "roami world state --json", "server json", nil},
	"world catalog":                      {"按分类、已解锁与关键词筛选建筑目录", "[--category CAT] [--unlocked] [--search Q] [--server URL] [--json]", "roami world catalog --unlocked --category energia", "category unlocked search server json", nil},
	"world map":                          {"查看指定 16x16 片区 ASCII 地图与占用统计", "[--cx 3 --cz 3] [--chunk CHUNK_ID] [--server URL] [--json]", "roami world map --cx 3 --cz 3", "cx cz chunk server json", nil},
	"world buy":                          {"在指定坐标建造建筑", "MODEL_ID --x X --z Z [--rot 0] [--label LABEL] [--op-id ID] [--server URL] [--json]", "roami world buy vegetacao/ipe_amarelo --x 52 --z 58", "x z rot label op-id server json", nil},
	"world road":                         {"批量铺设或清除道路与桥梁", "(--cells JSON_ARRAY | --from X1,Z1 --to X2,Z2 [--kind asphalt|dirt|bridge|erase]) [--server URL] [--json]", "roami world road --from 50,55 --to 58,55 --kind asphalt", "cells from to kind op-id server json", nil},
	"world unlock":                       {"解锁相邻 16x16 城市片区", "CHUNK_ID [--server URL] [--json]", "roami world unlock chunk_3_4", "server json", nil},
	"world propose":                      {"提交原子多步蓝图提案供人类市长审批", "--summary TEXT --ops JSON_ARRAY [--author ai-mayor] [--ttl SECONDS] [--server URL] [--json]", "roami world propose --summary '南岸风铃木林荫带' --ops '[{\"kind\":\"buy\",\"modelId\":\"vegetacao/ipe_amarelo\",\"x\":52,\"z\":60}]'", "summary ops author ttl server json", nil},
	"world blueprints":                   {"列出待审蓝图提案", "[--server URL] [--json]", "roami world blueprints --json", "server json", nil},
	"world approve":                      {"批准并执行指定待审蓝图", "ID [--server URL] [--json]", "roami world approve bp-1234abcd", "server json", nil},
	"world reject":                       {"驳回并移除指定待审蓝图", "ID [--server URL] [--json]", "roami world reject bp-1234abcd", "server json", nil},
	"world undo":                         {"一键回滚上一步城市操作", "[--server URL] [--json]", "roami world undo", "server json", nil},
	"model list":                         {"列出模型与能力", "[--json] [--all] [--refresh] [--enabled] [--route ID] [--free] [--capability NAME]", "roami model list --enabled --free --json", "json all refresh enabled route free capability", []string{"默认读取缓存；--refresh 显式读取上游目录，--all 包含尚未接入的模型。", "--route 接受保存的路由 ID、别名或网关模型 ID。", "--free 列出已确认免费的单模型与仅免费聚合池；advertised-zero 是上游标价，不代表路由保证。"}},
	"model allowance":                    {"查看当日模型额度与消耗余量", "[--json]", "roami model allowance --json", "json", []string{"返回当日网关消费、限额与放行状态，便于按成本选模或降级到 --free 池。"}},
	"model usage":                        {"查看模型网关用量统计", "[--days N] [--day YYYY-MM-DD] [--source S] [--agent KIND] [--json]", "roami model usage --days 7 --json", "days day source agent json", nil},
	"model sources":                      {"列出已配置的模型源（不含密钥）", "[--json]", "roami model sources --json", "json", nil},
	"model discover":                     {"从模型源上游刷新并拉取可用模型列表", "[--source ID] [--json]", "roami model discover --source openrouter --json", "source json", []string{"不传 --source 时刷新全部已配置模型源的目录缓存。"}},
	"doctor":                             {"全链路只读自检（执行器/模型网关/连接器/设备）", "[--json]", "roami doctor --json", "json", []string{"1 秒摸清当前节点已安装 Harness、网关可用模型数、连接器平台与 ADB 状态。"}},
	"connector ls":                       {"列出已注册的连接器插件及平台", "[--enabled] [--json]", "roami connector ls --enabled --json", "enabled json", []string{"按 manifest category=connector 发现全部数据连接器插件。"}},
	"connector accounts":                 {"汇总各连接器已授权账号", "[--plugin ID] [--platform P] [--json]", "roami connector accounts --json", "plugin platform json", []string{"并发扇出至所有已启用的连接器插件。"}},
	"connector sync":                     {"触发各连接器增量同步", "[--plugin ID] [--platform P] [--account ID] [--json]", "roami connector sync --json", "plugin platform account json", []string{"按账号游标增量拉取新消息/邮件，单个插件失败记入 partialErrors 不阻断其他源。"}},
	"connector query":                    {"跨源查询统一 ConnectorItem 数据", "[--q TEXT] [--hours N] [--since TS] [--unread] [--platform P] [--account ID] [--thread ID] [--limit N] [--plugin ID] [--json]", "roami connector query --hours 24 --unread --json", "q hours since unread platform account thread limit plugin json", []string{"跨飞书/钉钉/邮箱等连接器并发检索并按时间倒序合并为统一 ConnectorItem 信封。"}},
	"connector digest":                   {"生成跨源聚合摘要包", "[--hours N] [--platform P] [--unread] [--plugin ID] [--json]", "roami connector digest --hours 24 --json", "hours platform unread plugin json", []string{"一次调用聚合所有已启用连接器近 N 小时消息与邮件摘要。"}},
	"connector act":                      {"调用指定连接器的标准写/发信动作", "--plugin ID [--key value ...]", "roami connector act --plugin im-bridge --target USER --text \"收到\"", "plugin", []string{"透传至目标连接器的 act 处理器，完整保留策略门禁与 confirm_token 校验。"}},
	"version":                            {"查看版本", "", "roami version", "", nil},
	"completion":                         {"输出 Shell 补全脚本", "", "roami completion", "", []string{"输出 bash/zsh 补全脚本；会话补全安装使用 roami session completion。"}},
	"db history":                         {"查看已结束会话", "[--json]", "roami db history --json", "json", nil},
	"db prune dormant":                   {"预览或清理过期的休眠台账", "--before YYYY-MM-DD [--apply TOKEN] [--json]", "roami db prune dormant --before 2026-10-01", "before apply json", []string{"默认只预览。确认候选后提交预览确认码，清理前会备份数据库。"}},
	"db revive":                          {"恢复休眠会话", "SESSION [--json]", "roami db revive SESSION_ID --json", "json", nil},
	"db set-home":                        {"登记会话目录", "SESSION PATH", "roami db set-home SESSION_ID /path/to/project", "", nil},
	"db link-agent":                      {"关联 Agent 对话", "SESSION CONVERSATION_ID [KIND]", "roami db link-agent SESSION_ID CONVERSATION_ID codex", "", nil},
	"chrome url":                         {"读取当前页面网址", "[--target TAB_ID]", "roami chrome url --target TAB_ID", "", nil},
	"chrome title":                       {"读取当前页面标题", "[--target TAB_ID]", "roami chrome title --target TAB_ID", "", nil},
	"plugin config":                      {"查看或修改插件配置", "PLUGIN_ID [set KEY VALUE | unset KEY]", "roami plugin config PLUGIN_ID", "", nil},
	"project ls":                         {"列出项目", "[--json] [--server URL]", "roami project ls --json", "server json", nil},
	"project show":                       {"查看项目详情", "PROJECT_ID [--identity] [--json] [--server URL]", "roami project show PROJECT_ID --identity --json", "server json identity", nil},
	"project sessions":                   {"查看项目会话", "PROJECT_ID [--json] [--server URL]", "roami project sessions PROJECT_ID --json", "server json", nil},
	"project create":                     {"登记目录或克隆项目", "[PATH] [选项]", "roami project create . --name demo", "server json name clone provision-key base-dir", []string{"省略 PATH 时必须提供 --provision-key；--base-dir 指定新项目的父目录。"}},
	"project prefs":                      {"修改项目偏好", "PROJECT_ID [选项]", "roami project prefs PROJECT_ID --pinned true", "server json name pinned agent base", nil},
	"project activity":                   {"查看项目活动", "PROJECT_ID [--json] [--server URL]", "roami project activity PROJECT_ID --json", "server json", nil},
	"project remove":                     {"移除项目登记", "PROJECT_ID [--json] [--server URL]", "roami project remove PROJECT_ID", "server json", nil},
	"auth login":                         {"登录 Roami 服务", "[--server URL] [--stdin] [--json]", "roami auth login --server https://localhost:13579", "server stdin json", []string{"默认交互输入密码；脚本使用 --stdin 从标准输入读取 password/code JSON。"}},
	"auth logout":                        {"退出登录", "[--server URL] [--json]", "roami auth logout", "server json", nil},
	"auth status":                        {"查看登录状态", "[--server URL] [--json]", "roami auth status", "server json", nil},
	"db status":                          {"查看数据库状态", "[--json]", "roami db status --json", "json", nil},
	"db migrate":                         {"迁移数据库", "[--layout --dry-run | --layout --offline | --recover] [--json]", "roami db migrate --layout --dry-run", "layout dry-run offline recover json", []string{"正式布局迁移前须停止旧版本写入者；先用 --dry-run 只读核对。"}},
	"db backup":                          {"备份数据库", "[PATH] [--json]", "roami db backup /tmp/roami-backup", "json", nil},
	"db restore":                         {"恢复数据库备份集", "PATH [--json]", "roami db restore /tmp/roami-backup", "json", []string{"只能恢复到空实例。"}},
	"agent setup":                        {"安装 Agent 运行时依赖", "[--runtime-dir PATH] [--venv-dir PATH]", "roami agent setup", "runtime-dir venv-dir", nil},
	"agent init":                         {"初始化 Agent 运行时", "[--runtime-dir PATH] [--venv-dir PATH]", "roami agent init", "runtime-dir venv-dir", nil},
	"agent serve":                        {"启动 Agent 运行时", "[--runtime-dir PATH] [--venv-dir PATH]", "roami agent serve", "runtime-dir venv-dir", []string{"使用私有本地通道；公开 HTTP/SSE 通过 roami server 提供。"}},
	"agent status":                       {"查看 Agent 状态", "[--json]", "roami agent status", "json", nil},
	"agent installed-status":             {"查看本机 Agent 安装状态", "", "roami agent installed-status", "", nil},
	"agent prepare-upgrade":              {"暂停受管运行时以准备升级", "", "roami agent prepare-upgrade", "", nil},
	"agent resume-upgrade":               {"恢复升级后的受管运行时", "", "roami agent resume-upgrade", "", nil},
	"agent conversations":                {"列出 Agent 对话", "[--json]", "roami agent conversations", "json", nil},
	"agent identity":                     {"查看对话身份", "--conversation ID", "roami agent identity --conversation CONVERSATION_ID", "conversation json", nil},
	"agent preflight":                    {"核验团队自动运行就绪情况", "--conversation ID", "roami agent preflight --conversation CONVERSATION_ID", "conversation json", nil},
	"agent new":                          {"新建 Agent 对话", "[--title TEXT] [--key KEY]", "roami agent new --title review", "title key json", nil},
	"agent send":                         {"向对话发送消息", "--conversation ID (--text TEXT | --file PATH) [--key KEY]", "roami agent send --conversation CONVERSATION_ID --text '检查项目'", "conversation text file key json", nil},
	"agent wake":                         {"从外部唤醒项目对话", "--conversation ID --project ID --key KEY (--text TEXT | --file PATH)", "roami agent wake --conversation CONVERSATION_ID --project PROJECT_ID --key wake-1 --text '检查进展'", "conversation project key text file json", nil},
	"agent history":                      {"读取对话历史", "--conversation ID [--limit N] [--before CURSOR] [--branch ID]", "roami agent history --conversation CONVERSATION_ID --limit 20", "conversation limit before branch json", nil},
	"agent report":                       {"回报任务结果", "--task ID --run ID --revision N --file RESULT.json", "roami agent report --task TASK_ID --run RUN_ID --revision 1 --file result.json", "task run revision file json", nil},
	"agent reply":                        {"向来源 Main 回报会话任务", "--dispatch ID --file RESULT.json", "roami agent reply --dispatch DISPATCH_ID --file result.json", "dispatch file json", nil},
	"agent notify":                       {"向对话发送主动通知", "--conversation ID --source SOURCE --key KEY (--text TEXT | --file PATH)", "roami agent notify --conversation CONVERSATION_ID --source cli --key note-1 --text '检查完成'", "conversation source key text file json", nil},
	"agent steer":                        {"续接受管任务", "--task ID --revision N --key KEY (--text TEXT | --file PATH)", "roami agent steer --task TASK_ID --revision 1 --key steer-1 --text '补充测试'", "task revision key text file json", nil},
	"agent steering":                     {"查看任务续接状态", "--task ID --operation ID", "roami agent steering --task TASK_ID --operation OPERATION_ID", "task operation json", nil},
	"agent capability list":              {"搜索已安装能力", "[--kind KIND] [--query TEXT] [--limit N] [--offset N]", "roami agent capability list --query browser", "kind query limit offset json", nil},
	"agent capability show":              {"查看能力详情", "NAME", "roami agent capability show skill_read", "json", nil},
	"agent capability read":              {"读取任务 Skill", "SKILL --context FILE [--reference PATH]", "roami agent capability read SKILL_NAME --context context.json", "context reference call json", nil},
	"agent capability call":              {"调用已授权能力", "NAME --input JSON [--context FILE] [--turn ID] [--call ID]", "roami agent capability call CAPABILITY --input '{}' --context context.json", "input context turn call json", []string{"需当前运行的工具上下文；未知结果只能用原调用 ID 与原参数恢复，不可重复执行。"}},
	"agent reminder ls":                  {"查看提醒", "", "roami agent reminder ls", "json", nil},
	"agent reminder add":                 {"创建提醒", "--conversation ID --key KEY --text TEXT [时间选项]", "roami agent reminder add --conversation CONVERSATION_ID --key remind-1 --text '检查进展' --after-seconds 3600", "conversation key text file kind after-seconds when-ms daily-at timezone json", []string{"--after-seconds、--when-ms、--daily-at 必须且只能选择一项。", "--kind daily_brief 必须使用 --daily-at。"}},
	"agent reminder cancel":              {"取消提醒", "--id ID", "roami agent reminder cancel --id REMINDER_ID", "id json", nil},
	"agent notification-preferences get": {"查看通知偏好", "", "roami agent notification-preferences get", "json", nil},
	"agent notification-preferences set": {"替换通知偏好", "--file SETTINGS.json", "roami agent notification-preferences set --file settings.json", "file json", []string{"完整替换设置；先用 get 读取当前值。"}},
	"agent control ls":                   {"查看任务资源", "--task ID", "roami agent control ls --task TASK_ID", "task json", nil},
	"agent control show":                 {"查看资源控制状态", "--resource ID", "roami agent control show --resource RESOURCE_ID", "resource json", nil},
	"agent control pause":                {"暂停资源输入", "--resource ID", "roami agent control pause --resource RESOURCE_ID", "resource json", []string{"实际停止输入并释放租约后才返回 takeoverReady；暂停中使用 show 核对。"}},
	"agent control resume":               {"继续资源输入", "--resource ID", "roami agent control resume --resource RESOURCE_ID", "resource json", nil},
	"agent trace":                        {"查看执行追踪", "(--turn ID | --task ID) [--format json|chrome]", "roami agent trace --task TASK_ID --format json", "turn task format", nil},
	"speech transcribe":                  {"识别 WAV 音频", "--file AUDIO.wav --file-root ROOT --expected-file-sha256 SHA [--server URL] [--json]", "roami speech transcribe --file /tmp/audio.wav --file-root /tmp --expected-file-sha256 SHA --json", "file file-root expected-file-sha256 server json", []string{"沿用节点登录与语音配置；只上传一次，不自动重试。回执含原始响应与音频摘要；识别结果不表示内容已获批准。"}},
	"project okr show":                   {"查看目标工作区", "PROJECT_ID [--server URL] [--json]", "roami project okr show PROJECT_ID --json", "server file json", nil},
	"project okr roster":                 {"查看已确认的团队成员绑定", "PROJECT_ID [--server URL] [--json]", "roami project okr roster PROJECT_ID --json", "server json", nil},
	"project okr save":                   {"保存目标工作区", "PROJECT_ID --file JSON|- [--server URL] [--json]", "roami project okr save PROJECT_ID --file request.json --json", "server file json", []string{"写入需当前修订；冲突时重新读取，未知结果先核对，不自动重试。"}},
	"project okr sync":                   {"同步目标文件", "PROJECT_ID --file JSON|- [--server URL] [--json]", "roami project okr sync PROJECT_ID --file request.json --json", "server file json", []string{"写入需当前修订；冲突时重新读取，未知结果先核对，不自动重试。"}},
	"project okr memory":                 {"修改项目记忆", "PROJECT_ID --file JSON|- [--server URL] [--json]", "roami project okr memory PROJECT_ID --file request.json --json", "server file json", []string{"写入需当前修订；冲突时重新读取，未知结果先核对，不自动重试。"}},
	"project okr record":                 {"记录目标观测值", "PROJECT_ID --file JSON|- [--server URL] [--json]", "roami project okr record PROJECT_ID --file request.json --json", "server file json", []string{"写入需当前修订；冲突时重新读取，未知结果先核对，不自动重试。"}},
	"project okr collect":                {"提交采集批次", "PROJECT_ID --file JSON|- [--server URL] [--json]", "roami project okr collect PROJECT_ID --file request.json --json", "server file json", []string{"写入需当前修订；冲突时重新读取，未知结果先核对，不自动重试。"}},
	"project okr review":                 {"提交目标复盘", "PROJECT_ID --file JSON|- [--server URL] [--json]", "roami project okr review PROJECT_ID --file request.json --json", "server file json", []string{"写入需当前修订；冲突时重新读取，未知结果先核对，不自动重试。"}},
	"agent install-bundle":               {"安装 Agent 运行包", "--archive PATH --destination PATH [选项]", "roami agent install-bundle --archive release.tgz --destination /tmp/release", "archive destination expected-version activate check bin-dir", nil},
	"agent install-probe":                {"检查 Agent 安装", "--runtime-dir PATH [--venv-dir PATH]", "roami agent install-probe --runtime-dir /tmp/runtime", "runtime-dir venv-dir", nil},
	"agent mcp install":                  {"安装独立 MCP 服务", "[--runtime-dir PATH]", "roami agent mcp install", "runtime-dir home-root data-root socket", []string{"独立 MCP 服务；在 Agent 环境中配置 ROAMI_MCP_SOCKET。"}},
	"agent mcp serve":                    {"启动独立 MCP 服务", "[--runtime-dir PATH]", "roami agent mcp serve", "runtime-dir home-root data-root socket", nil},
	"agent mcp status":                   {"查看 MCP 服务状态", "[--socket PATH]", "roami agent mcp status", "home-root data-root socket", nil},
	"agent gateway settings":             {"查看模型网关设置", "", "roami agent gateway settings", "", nil},
	"agent gateway usage":                {"查看模型网关用量", "[--days N]", "roami agent gateway usage --days 7", "days", nil},
	"agent gateway configure":            {"替换模型计价与每日额度配置", "--file JSON|-", "roami agent gateway configure --file settings.json", "file", nil},
	"agent gateway reconcile":            {"核对未知调用费用", "--call ID --file JSON|-", "roami agent gateway reconcile --call CALL_ID --file receipt.json", "call file", nil},
	"agent gateway binding":              {"查看网关绑定", "[--data-root PATH]", "roami agent gateway binding", "data-root", nil},
	"agent execution catalog":            {"查看已安装执行器", "[--commands NAMES] [--json]", "roami agent execution catalog --json", "commands json", []string{"只读检查安装与常驻 TUI 托管能力；不证明鉴权可用或额度充足。"}},
	"agent execution context":            {"查看当前执行上下文", "[--json]", "roami agent execution context --json", "json", []string{"只读当前原生运行；不授予发布权限。"}},
	"agent execution capability-input":   {"核对原生能力调用的模型输入摘要", "--key LAUNCH_KEY --capability NAME --request REQUEST_ID", "roami agent execution capability-input --key LAUNCH_KEY --capability NAME --request REQUEST_ID", "key capability request", nil},
	"agent execution launch":             {"启动执行器任务", "--file SPEC.json", "roami agent execution launch --file SPEC.json", "file", []string{"SPEC.json 中 persistent=true 保留交互会话，直到显式 close；默认是一次性执行。", "projectId 创建新的项目 worktree；同时指定 workspaceId 时复用已登记工作区，不 fetch/reset。", "受管 Claude 启动和可信恢复可同时配置 Gateway model 与 classifierModel。套餐或计费模型需要明确设置 allowMetered=true。", "续接已有 sessionId 需可验证的生命周期回调。"}},
	"agent execution send-message":       {"投递执行器消息", "--file JSON|-", "roami agent execution send-message --file JSON|-", "file", []string{"回执只表示投递结果，仍需核对执行与交付结果。"}},
	"agent execution prepared":           {"核验待绑定的已就绪原生实例", "--key LAUNCH_KEY", "roami agent execution prepared --key LAUNCH_KEY", "key", []string{"只读核验初始轮次、模型配置、原生身份和空闲证明，不派发任务。"}},
	"agent execution observe-model":      {"核对同一请求的 Claude 会话模型", "--file JSON|-", "roami agent execution observe-model --file request.json", "file", []string{"使用原选模请求及同一 key，从原生回执或终端记录核对模型，再保存对账结果。"}},
	"agent execution select-model":       {"切换已绑定的 Claude 会话模型", "--file JSON|-", "roami agent execution select-model --file request.json", "file", []string{"请求包含 key、preparedFrom、expectedModel 和已配置模型 ID model。默认只允许免费模型。明确选择套餐额度或计费模型时传 allowMetered: true。仅对当前会话生效。", "恢复原生终端外部改选时，model 与 expectedModel 相同，observedNativeModel 填原生回执确认的模型。本模式只允许免费路由。"}},
	"agent execution status":             {"查看执行器任务状态", "--key LAUNCH_KEY", "roami agent execution status --key LAUNCH_KEY", "key", nil},
	"agent execution cancel":             {"取消执行器任务", "--key LAUNCH_KEY", "roami agent execution cancel --key LAUNCH_KEY", "key", nil},
	"agent execution close":              {"关闭执行器任务", "--key LAUNCH_KEY", "roami agent execution close --key LAUNCH_KEY", "key", nil},
	"agent execution cleanup":            {"清理执行器任务资源", "--key LAUNCH_KEY", "roami agent execution cleanup --key LAUNCH_KEY", "key", nil},
	"agent execution run":                {"运行执行器任务", "--file SPEC.json", "roami agent execution run --file SPEC.json", "file", nil},
	"agent execution hold":               {"管理原生工作区租约", "--file JSON|-", "roami agent execution hold --file JSON|-", "file", nil},
	"agent execution reconcile-native":   {"核对原生停止证据", "--key LAUNCH_KEY --file JSON|-", "roami agent execution reconcile-native --key LAUNCH_KEY --file JSON|-", "key file", nil},
	"agent execution reconcile-session":  {"核对会话输入变更与停止证据", "--key LAUNCH_KEY", "roami agent execution reconcile-session --key LAUNCH_KEY", "key", nil},
	"agent execution hook-config":        {"输出执行器生命周期配置", "--executor claude|codex|antigravity|pi|opencode", "roami agent execution hook-config --executor codex", "executor", nil},
	"agent execution event":              {"接收生命周期事件", "--executor claude|codex|antigravity|pi|opencode --file JSON|-", "roami agent execution event --executor codex --file JSON|-", "executor file", nil},
	"agent execution notify":             {"转发 Codex 完成通知", "--executor codex --chain PATH --notification JSON", "roami agent execution notify --executor codex --chain PATH --notification JSON", "executor chain notification", nil},
	"agent capability market sources":    {"查看能力市场来源", "", "roami agent capability market sources", "json", nil},
	"agent capability market search":     {"搜索能力市场", "--input JSON [--context FILE] [--call ID]", "roami agent capability market search --input '{\"source\":\"skills-sh\",\"query\":\"find-skills\"}'", "input context call json", nil},
	"agent capability market preview":    {"预览能力安装选项", "--input JSON [--context FILE] [--call ID]", "roami agent capability market preview --input '{\"source\":\"skills-sh\",\"id\":\"OWNER/REPO/SKILL\",\"version\":\"\"}'", "input context call json", []string{"预览固定下载选项，有效期十分钟；安装是单独操作。"}},
	"agent capability market install":    {"安装已预览能力", "--input JSON [--context FILE] [--call ID]", "roami agent capability market install --input '{\"previewId\":\"PREVIEW_ID\",\"option\":0}'", "input context call json", []string{"不覆盖已有名称；MCP 初始不连接，npm CLI 首次调用才下载固定包。"}},
	"chrome setup":                       {"安装或更新浏览器自动化依赖", "", "roami chrome setup", "", nil},
	"chrome goto":                        {"打开网址", "URL [--wait-until load|domcontentloaded|commit]", "roami chrome goto https://example.com --target TAB_ID", "", nil},
	"chrome click":                       {"点击元素", "SELECTOR", "roami chrome click \"button.submit\" --target TAB_ID", "", nil},
	"chrome fill":                        {"填写表单", "SELECTOR TEXT", "roami chrome fill \"#name\" \"demo\" --target TAB_ID", "", nil},
	"chrome type":                        {"逐字输入", "SELECTOR TEXT", "roami chrome type \"#name\" \"demo\" --target TAB_ID", "", nil},
	"chrome upload":                      {"选择本机文件", "SELECTOR ABSOLUTE_PATH --target TAB_ID [选项]", "roami chrome upload \"input[type=file]\" /tmp/report.pdf --target TAB_ID", "", nil},
	"chrome press":                       {"发送按键", "[SELECTOR] KEY", "roami chrome press Enter --target TAB_ID", "", nil},
	"chrome text":                        {"读取可见文本", "[SELECTOR]", "roami chrome text body --target TAB_ID", "", nil},
	"chrome html":                        {"读取页面 HTML", "[SELECTOR]", "roami chrome html --target TAB_ID", "", nil},
	"chrome attr":                        {"读取元素属性", "SELECTOR ATTRIBUTE", "roami chrome attr a href --target TAB_ID", "", nil},
	"chrome eval":                        {"执行页面 JavaScript", "SCRIPT", "roami chrome eval \"document.title\" --target TAB_ID", "", nil},
	"chrome wait":                        {"等待元素出现", "SELECTOR", "roami chrome wait \"#result\" --target TAB_ID", "", nil},
	"chrome screenshot":                  {"保存页面截图", "[PATH] [选项]", "roami chrome screenshot /tmp/page.png --target TAB_ID --full", "", nil},
	"chrome pdf":                         {"导出页面 PDF", "[PATH]", "roami chrome pdf /tmp/page.pdf --target TAB_ID", "", nil},
	"chrome sleep":                       {"休眠后台标签页", "--target TAB_ID --no-focus", "roami chrome sleep --target TAB_ID --no-focus", "", nil},
	"chrome wake":                        {"唤醒标签页", "--target TAB_ID", "roami chrome wake --target TAB_ID", "", nil},
	"chrome new":                         {"新建标签页", "[URL] [--origin human|agent]", "roami chrome new https://example.com --origin human", "", nil},
	"chrome capabilities":                {"查看驱动能力与浏览器身份", "", "roami chrome capabilities", "", nil},
	"chrome observe":                     {"观察页面状态", "--target TAB_ID [--screenshot PATH]", "roami chrome observe --target TAB_ID", "", nil},
	"chrome snapshot":                    {"捕获跨 iframe 语义快照与 @ref", "[--interactive] [--max-chars N] [--target TAB_ID]", "roami chrome snapshot --interactive --target TAB_ID", "", nil},
	"chrome batch":                       {"单轮执行声明式多步 JSON", "[STEPS_JSON] [--max-steps N] [--target TAB_ID]", "echo '[{\"op\":\"title\"}]' | roami chrome batch --target TAB_ID", "", nil},
	"chrome dialog":                      {"处理页面弹窗", "accept|dismiss [TEXT] [--target TAB_ID]", "roami chrome dialog accept --target TAB_ID", "", nil},
	"chrome handoff":                     {"移交标签页给人工控制", "[--reason manual_takeover|captcha_challenge|permission_prompt|login_required] [--target TAB_ID]", "roami chrome handoff --reason captcha_challenge --target TAB_ID", "", nil},
	"chrome takeover":                    {"将标签页控制权交还智能体", "[--target TAB_ID]", "roami chrome takeover --target TAB_ID", "", nil},
	"chrome tabs":                        {"列出标签页与稳定 ID", "", "roami chrome tabs", "", nil},
	"chrome close":                       {"关闭标签页", "[--target TAB_ID] [--no-focus] [--only-if-background]", "roami chrome close --target TAB_ID", "", nil},
	"chrome record start":                {"开始录制画面", "PATH.mp4 [--target TAB_ID]", "roami chrome record start /tmp/demo.mp4 --target TAB_ID", "", nil},
	"chrome record stop":                 {"停止录制并保存", "", "roami chrome record stop", "", nil},
	"chrome record status":               {"查看录制状态", "", "roami chrome record status", "", nil},
	"chrome operation-status":            {"查看持久化动作回执", "--operation-id ID --receipt-root PATH", "roami chrome operation-status --operation-id OPERATION_ID --receipt-root /tmp/receipts", "", nil},
	"chrome operation-cancel":            {"取消指定浏览器动作", "--operation-id ID --receipt-root PATH", "roami chrome operation-cancel --operation-id OPERATION_ID --receipt-root /tmp/receipts", "", nil},
	"plugin ls":                          {"列出插件", "[--json] [--removed]", "roami plugin ls [--json] [--removed]", "", nil},
	"plugin install":                     {"安装外部插件", "PATH|PACKAGE.tgz", "roami plugin install PATH|PACKAGE.tgz", "", nil},
	"plugin uninstall":                   {"卸载插件", "PLUGIN_ID [--purge]", "roami plugin uninstall PLUGIN_ID [--purge]", "", []string{"--purge 同时删除配置与数据；内置插件默认可恢复。"}},
	"plugin restore":                     {"恢复内置插件", "PLUGIN_ID", "roami plugin restore PLUGIN_ID", "", nil},
	"plugin info":                        {"查看插件详情", "PLUGIN_ID [--json]", "roami plugin info PLUGIN_ID [--json]", "", nil},
	"plugin enable":                      {"启用插件", "PLUGIN_ID", "roami plugin enable PLUGIN_ID", "", nil},
	"plugin disable":                     {"停用插件", "PLUGIN_ID", "roami plugin disable PLUGIN_ID", "", nil},
	"plugin run":                         {"调用插件命令", "PLUGIN.COMMAND [--key value ...]", "roami plugin run PLUGIN.COMMAND [--key value ...]", "", nil},
	"plugin findings":                    {"查看互审结果", "[--json]", "roami plugin findings [--json]", "", nil},
	"plugin notifications":               {"查看通知", "[--json]", "roami plugin notifications [--json]", "", nil},
	"plugin audit":                       {"查看审计日志", "[PLUGIN_ID] [--json]", "roami plugin audit [PLUGIN_ID] [--json]", "", nil},
	"plugin status":                      {"查看插件守护进程状态", "", "roami plugin status ", "", nil},
	"plugin track":                       {"登记会话供插件跟踪", "SESSION [--label KEY=VALUE ...]", "roami plugin track SESSION [--label KEY=VALUE ...]", "", nil},
	"plugin daemon":                      {"启动插件守护进程", "[--foreground]", "roami plugin daemon [--foreground]", "", nil},
	"skill ls":                           {"列出内置 Skill 及各家 Agent 安装状态（别名 list）", "[--json]", "roami skill ls", "json", nil},
	"skill show":                         {"查看内置 Skill 正文", "[NAME]", "roami skill show roami", "", []string{"省略 NAME 时默认查看 roami。"}},
	"skill install":                      {"将内置 roami Skill 安装到各家 Agent 技能目录", "[NAME...] [--target TARGETS] [--dir PATH] [--json]", "roami skill install", "target dir json", []string{"默认安装 roami 到 ~/.agents/skills 及本机已检测到的 Claude Code、Codex、Antigravity、OpenCode、Pi、MiniMax Code 目录。", "支持 --target all（安装到全部受支持目录）、逗号分隔目标名，或 --dir 指定任意目录；重复执行幂等更新。"}},
}

func GuidePage(name string) Page {
	g := commandGuides[name]
	p := Page{Command: "roami " + name, Summary: g.summary, Usage: []string{strings.TrimSpace("roami " + name + " " + g.syntax)}, Notes: g.notes}
	if g.example != "" {
		p.Examples = []Entry{{Name: g.example}}
	}
	p.More = "roami --help"
	if index := strings.LastIndex(name, " "); index >= 0 {
		p.More = "roami " + name[:index] + " --help"
	}
	return p
}

// Flag descriptions and defaults come from the parser that executes the command.
type commandFlags struct {
	*flag.FlagSet
	page           func() Page
	usageRequested bool
}

// Resolve the output stream after parsing, so errors keep stdout clean.
func (fs *commandFlags) Parse(args []string) error {
	fs.usageRequested = false
	err := fs.FlagSet.Parse(args)
	if fs.usageRequested {
		output := os.Stderr
		if err == flag.ErrHelp {
			output = os.Stdout
		}
		_ = fs.page().Render(output)
	}
	return err
}

func NewCommandFlags(name string) *commandFlags {
	fs := &commandFlags{FlagSet: flag.NewFlagSet(name, flag.ContinueOnError)}
	fs.Usage = func() { fs.usageRequested = true }
	fs.page = func() Page {
		p := GuidePage(name)
		if p.Summary == "" {
			p.Summary = "命令参数"
			p.Usage = []string{"roami " + name + " [参数]"}
		}
		var rows []Entry
		guide, indexed := commandGuides[name]
		allowed := strings.Fields(guide.options)
		fs.VisitAll(func(f *flag.Flag) {
			if indexed && !slices.Contains(allowed, f.Name) {
				return
			}
			valueName, description := flag.UnquoteUsage(f)
			label := "--" + f.Name
			if valueName != "" {
				label += " " + strings.ToUpper(valueName)
			}
			if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
				description += fmt.Sprintf("（默认 %s）", f.DefValue)
			}
			rows = append(rows, Entry{Name: label, Description: description})
		})
		p.Sections = []Section{{Title: "参数", Entries: rows}}
		return p
	}
	return fs
}
