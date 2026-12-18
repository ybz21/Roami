(() => {
  const root = document.documentElement;
  const coarse = window.matchMedia('(pointer: coarse)');
  const setPointer = () => { root.dataset.pointer = coarse.matches ? 'coarse' : 'fine'; };
  setPointer();
  coarse.addEventListener('change', setPointer);

  const zh = {
    'nav.features': '功能', 'nav.tour': '导览', 'nav.start': '快速开始', 'nav.android': 'Android',
    'hero.eyebrow': 'Roami，掌管众多智能体的神',
    'hero.title': 'Agent 在开发机上干活，<br>你在手机上掌控全局。',
    'hero.lead': '一个远程控制台，统管 Claude Code、Codex、OpenCode、Pi 等编程 Agent。通过浏览器或 Android App 启动会话、发送指令、跟进进展、接管终端。',
    'hero.cta': '快速开始', 'hero.download': '下载安装',
    'features.title': '你可以用它做什么',
    'f1.t': '远程掌控编程 Agent', 'f1.d': '在同一个控制台管理 Claude Code、Codex、OpenCode 和 Pi。启动持久会话、查看输出、追加指令，随时接管终端。',
    'f2.t': '在一场对话里协调工作', 'f2.d': '向内置助手描述任务、查看进展、继续讨论。任务、消息和记忆就在对话旁边。',
    'f3.t': '按项目组织任务', 'f3.d': '仓库下集中展示任务、worktree、会话和分支。独立改动各用一个 worktree，对比多个 Agent 的尝试，或通过蜂群协作。',
    'f4.t': '换个设备继续', 'f4.d': '手机上看结果、补指令，回到电脑接手完整工作台。关闭客户端不会关闭服务器上的会话。',
    'f5.t': '扩展助手的能力', 'f5.d': '创建或导入 Skill，配置 MCP 和 CLI，安装插件，也能从市场发现能力。',
    'f6.t': '直接使用真实开发工具', 'f6.d': '文件与 Git、开发机上的 Chrome、镜像的 Android 设备；机器多了，用中心接到同一个控制台。',
    'tour.title': '产品导览',
    't1.t': '项目：从仓库到运行中的工作', 't1.d': '每个仓库集中展示会话、worktree、任务和活动。专业会话可按对话阅读，需要时一键回到原始终端。',
    't2.t': '能力中心：Agent、工具与市场', 't2.d': 'Agent、插件、Skill、MCP、CLI 与市场集中管理。检查版本、配置启动命令，导入前可预览并修改。',
    't3.t': '工具：文件、浏览器与真机', 't3.d': '浏览、预览、编辑文件并查看 Git。镜像开发机上的 Chrome（含标签页与登录态），或通过 ADB 连接的 Android 设备。',
    'start.title': '三步上手',
    's1.t': '安装到开发机', 's1.d': '支持 Linux / macOS，x86-64 / ARM64。以 systemd 或 launchd 常驻服务运行，无需预装 Python、Go 或 Node。',
    's2.t': '打开控制台', 's2.d': '访问 https://<开发机地址>:13579，首次设置访问密码，再在设置中配置助手模型。',
    's3.t': '添加项目并开始', 's3.d': '在项目页添加仓库，启动任务或终端；同一局域网、VPN 或隧道内的任意设备都能继续。',
    'start.more': '另提供 .deb、.dmg、.msi 与便携压缩包。', 'start.releases': '全部版本',
    'android.title': 'Android App', 'android.d': '在 Android 8.0 及以上安装 roami.apk，填写服务器地址并登录。App 是远程客户端，Agent 始终在你自己的机器上运行。',
    'android.cta': '下载 APK',
    'myth.title': '众多 Agent，一个指挥入口', 'myth.d': '在我们的品牌神话里，Roami 统御 Claude Code、Codex、OpenCode、Pi 等各具神力的智能体；他手中的手机，将分散的力量汇于掌中。',
    'foot.source': '源码', 'foot.features': '完整功能', 'foot.roadmap': 'Roadmap', 'foot.issues': '反馈',
  };
  const meta = {
    en: { title: document.title, toggle: '中文', aria: '切换到中文' },
    zh: { title: 'Roami — 随时随地掌控你的编程 Agent', toggle: 'EN', aria: 'Switch to English' },
  };

  const nodes = [...document.querySelectorAll('[data-i18n]')];
  const en = new Map(nodes.map((n) => [n, n.innerHTML]));
  const hrefs = [...document.querySelectorAll('[data-href-zh]')].map((a) => [a, a.getAttribute('href')]);

  function apply(lang) {
    const isZh = lang === 'zh';
    root.lang = isZh ? 'zh-CN' : 'en';
    for (const n of nodes) {
      const k = n.dataset.i18n;
      if (!isZh) n.innerHTML = en.get(n);
      else if (k === 'hero.title') n.innerHTML = zh[k];
      else if (zh[k]) n.textContent = zh[k];
    }
    for (const [a, h] of hrefs) a.setAttribute('href', isZh ? a.dataset.hrefZh : h);
    for (const img of document.querySelectorAll('img[data-shot]')) {
      img.src = `assets/${img.dataset.shot}.${isZh ? 'zh' : 'en'}.webp`;
    }
    document.title = meta[lang].title;
    document.getElementById('lang-label').textContent = meta[lang].toggle;
    document.getElementById('lang-toggle').setAttribute('aria-label', meta[lang].aria);
  }

  const param = new URLSearchParams(location.search).get('lang');
  let lang = param || localStorage.getItem('roami-site-lang')
    || (/^zh/i.test(navigator.language) ? 'zh' : 'en');
  if (lang !== 'zh') lang = 'en';
  if (lang === 'zh') apply('zh');

  document.getElementById('lang-toggle').addEventListener('click', () => {
    lang = lang === 'zh' ? 'en' : 'zh';
    localStorage.setItem('roami-site-lang', lang);
    apply(lang);
  });

  for (const btn of document.querySelectorAll('[data-copy]')) {
    btn.addEventListener('click', async () => {
      const text = document.getElementById(btn.dataset.copy).textContent;
      try { await navigator.clipboard.writeText(text); } catch { return; }
      btn.classList.add('done');
      btn.querySelector('use').setAttribute('href', '#i-check');
      setTimeout(() => {
        btn.classList.remove('done');
        btn.querySelector('use').setAttribute('href', '#i-copy');
      }, 1500);
    });
  }
})();
