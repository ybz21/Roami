# 团队管理与聊天调整

[设计概览](index.html) · [产品设计](product.html) · [技术设计](tech.html) · [可点击原型](prototype.html) · [验收记录](acceptance.md)

项目「团队」标签下直接进入聊天工作台。默认左侧群聊置首，中央唯一对话是群聊，右侧是办公室与任务。Main 和成员从左栏直达，历史成员可展开。左栏顶行右侧的「添加成员」打开表单，「团队设置」打开全队管理。Main 和成员行的齿轮直接进入各自设置。办公室、任务和管理共用右栏边界。

| 操作 | 样例走法 |
| --- | --- |
| 聊天 | 给群聊、Main、B站维护分别输入或留附件，往返后位置和草稿保留。Main 的「高」可切换样例推理强度，会话模型按钮可查看记录。 |
| 对象菜单 | 点 B站维护行尾齿轮，默认打开「设置」。用同一标题栏的「产物」打开第 57 轮投稿核对文件和凭据，「任务」查看本轮和历史轮次，详情返回原标签。右键菜单和手机目录行尾可到同一成员。 |
| 管理 | 左栏「添加成员」一步到表单。「团队设置」管理团队资料、派发和停工，也可切换到名册。Main 设置区分执行和审查模型。关闭后保留原对话、草稿及阅读位置。 |
| 项目与协作 | 项目标题的「聊天调整」显示版本 12 和基线。桌面会话标题、Claude/Codex 标志、可用的「打开工作会话」同行。右栏办公室和任务可切换，关闭后从对话头的「协作」找回。手机对话头提供对话列表、协作、添加和团队设置。 |

同节点 [18327 预览](http://192.168.120.91:18327/index.html)用于本轮评审，[18326 预览](http://192.168.120.91:18326/index.html)保留作比较。

PR #1322 的 [产品构建隔离样例](http://192.168.120.91:18332/#/projects/review-project/okr/swarm)使用同一项目入口。产品与原型的验收证据见 [验收记录](acceptance.md)。

## 在当前工作树预览

首次构建先在 `frontend/` 运行 `npm ci`。然后从仓库根目录运行：

```bash
bash docs/design/20261204-swarm-management-chat/build-preview.sh
```

脚本会在本设计目录生成 `assets/office.js` 及 `assets/conversation-preview.js/.css`。用 Chrome 打开本目录的 `index.html`，点击「打开原型」。这些构建资源由本目录的 `.gitignore` 忽略。

## 导出独立预览

指定一个新的仓库外目录，可导出带动画资源的完整预览。

```bash
bash docs/design/20261204-swarm-management-chat/build-preview.sh /tmp/roami-team-management-preview
```

在 Chrome 打开输出目录的 `index.html`。两种预览均通过相对路径加载 `createStudio`、Three.js 和 `ConversationComposer`，无需访问模型、团队服务或外部 CDN。

成员、路由、费用和操作回执为交互样例，刷新重置。独立设计稿以简体中文展示，产品接入时沿用中英文 i18n。
