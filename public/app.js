const app = document.getElementById('app');
const toastEl = document.getElementById('toast');
const modalRoot = document.getElementById('modal-root');

const state = {
  user: null,
  config: null,
  booted: false,
  renderToken: 0,
};

const ROLE_LABELS = {
  admin: '租户管理员',
  recruiter: '招聘官',
  interviewer: '面试官',
  observer: '观察员',
  auditor: '审计员',
};
const MODE_LABELS = { onsite: '现场面试', video: '视频面试' };
const STATUS = {
  awaiting_consent: ['待候选人同意', 'gold'],
  ready: ['可采集', 'teal'],
  processing: ['处理中', 'navy'],
  transcript_ready: ['待 AI 评估', 'navy'],
  review: ['待人工复核', 'gold'],
  completed: ['已完成', 'green'],
  manual: ['手动模式', 'gray'],
  consent_revoked: ['已撤回同意', 'red'],
  failed: ['处理失败', 'red'],
  cancelled: ['已取消', 'gray'],
};
const SCOPE_STATUS = {
  granted: ['已同意', 'green'],
  refused: ['已拒绝', 'red'],
  revoked: ['已撤回', 'gray'],
  not_requested: ['未确认', 'gray'],
};
const SCOPE_LABELS = {
  record: '录制/上传面试音频',
  transcribe: '将音频转写为文字',
  ai_evaluate: '使用 AI 生成证据化评分草稿',
};
const AUDIT_LABELS = {
  'auth.login': '登录',
  'session.created': '创建面试会话',
  'consent.granted': '候选人同意',
  'consent.refused': '候选人拒绝',
  'consent.withdrawn': '候选人撤回',
  'consent.link_rotated': '重新生成同意链接',
  'audio.uploaded': '上传音频',
  'transcript.created': '创建转录',
  'transcript.demo_created': '创建演示转录',
  'evaluation.created': '生成 AI 评分草稿',
  'evaluation.item_updated': '保存人工复核',
  'evaluation.submitted': '提交评分卡',
  'session.manual_completed': '完成手动记录',
  'scorecard.exported': '导出评分卡',
  'retention.audio_deleted': '清理过期音频',
  'retention.transcript_deleted': '清理过期转录',
  'retention.session_purged': '清理过期会话',
  'audit.exported': '导出审计日志',
  'observer.granted': '授权观察员',
  'observer.removed': '撤销观察员',
  'job.created': '创建职位',
  'job.updated': '更新职位',
  'job.published': '发布职位',
  'application.created': '新增候选人申请',
  'application.updated': '更新候选人阶段',
  'channel.connected': '连接渠道',
  'agent.job_intake_completed': 'Job Intake Agent 完成',
  'agent.job_intake_approved': '批准 Job Intake',
  'agent.job_intake_rejected': '拒绝 Job Intake',
  'agent.review_completed': 'Review Agent 完成',
  'agent.screening_completed': 'Screening Agent 完成',
  'ats.synced': '同步 ATS 职位',
  'hiring_memory.created': '添加 Hiring Memory',
  'hiring_memory.updated': '更新 Hiring Memory',
  'copilot.asked': 'Copilot 提问',
  'platform.subscription_updated': '修改租户订阅',
  'transcribe.failed': '转写失败',
  'evaluate.failed': '评估失败',
};
const ROLE_ACCOUNTS = [
  ['recruiter@demo.local', 'recruiter', '招聘官'],
  ['interviewer@demo.local', 'interviewer', '面试官'],
  ['admin@demo.local', 'admin', '管理员'],
  ['observer@demo.local', 'observer', '观察员'],
  ['auditor@demo.local', 'auditor', '审计员'],
];

function esc(value) {
  return String(value ?? '').replace(/[&<>"']/g, (ch) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[ch]));
}

function attr(value) { return esc(value); }

function fmtDate(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return esc(iso);
  return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' });
}
function fmtShort(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return esc(iso);
  return d.toLocaleDateString('zh-CN', { month: '2-digit', day: '2-digit' });
}
function fmtTime(ms) {
  const n = Number(ms || 0);
  const s = Math.max(0, Math.floor(n / 1000));
  return `${String(Math.floor(s / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`;
}
function fmtBytes(n) {
  if (!n) return '';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  return `${(n / 1024 / 1024).toFixed(1)} MB`;
}
function badge(label, color) { return `<span class="badge ${color}">${esc(label)}</span>`; }
function statusBadge(status) {
  const [label, color] = STATUS[status] || [status, 'gray'];
  return badge(label, color);
}
function scopeStatusBadge(status) {
  const [label, color] = SCOPE_STATUS[status] || [status, 'gray'];
  return badge(label, color);
}
function speakerLabel(speaker) {
  if (speaker === 'candidate') return '候选人';
  if (speaker === 'interviewer') return '面试官';
  if (String(speaker).startsWith('speaker_')) return `说话人 ${esc(String(speaker).slice(8))}`;
  return esc(speaker || '未知');
}
function initials(name) {
  const s = String(name || '?').trim();
  return s ? s.slice(0, 1) : '?';
}
function toast(message, type = '') {
  toastEl.textContent = message;
  toastEl.className = `toast show ${type}`;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => { toastEl.className = 'toast'; }, 3400);
}

async function api(path, options = {}) {
  const headers = { ...(options.headers || {}) };
  if (options.body && typeof options.body === 'string' && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json';
  }
  const response = await fetch(path, { credentials: 'same-origin', ...options, headers });
  const text = await response.text();
  let data;
  try { data = text ? JSON.parse(text) : {}; } catch { data = { raw: text }; }
  if (!response.ok) {
    const message = data?.error?.message || `请求失败（${response.status}）`;
    const error = new Error(message);
    error.status = response.status;
    error.code = data?.error?.code;
    throw error;
  }
  return data;
}

function navigate(path, replace = false) {
  if (location.pathname + location.search === path) { render(); return; }
  history[replace ? 'replaceState' : 'pushState']({}, '', path);
  render();
}

function authErrorMessage(error) {
  if (error.status === 401) {
    state.user = null;
    navigate('/login');
    return;
  }
  toast(error.message || '加载失败', 'error');
}

function shell(active, content) {
  const user = state.user;
  const nav = [];
  if (user.role === 'auditor') {
    nav.push(['/audit', '审计日志', '审', 'audit']);
  } else if (user.isPlatformAdmin) {
    nav.push(['/platform', '平台经营', '⌂', 'platform']);
    nav.push(['/platform/billing', '账单与收款', '¥', 'platform-billing']);
    nav.push(['/platform/audit', '平台审计', '审', 'platform']);
  } else {
    nav.push(['/', '概览', '◈', 'dashboard']);
    if (['admin', 'recruiter', 'interviewer'].includes(user.role)) nav.push(['/ai-desk', 'AI Hiring Desk', '✦', 'ai-desk']);
    nav.push(['/jobs', '职位与发布', '▤', 'jobs']);
    if (['admin', 'recruiter'].includes(user.role)) nav.push(['/talent', '人才库', '◌', 'talent']);
    nav.push(['/sessions', '面试会话', '◎', 'sessions']);
    if (['admin', 'recruiter', 'interviewer'].includes(user.role)) nav.push(['/interview-proposals', '面试安排', '◷', 'scheduling']);
    if (['admin', 'recruiter', 'auditor'].includes(user.role)) nav.push(['/offers', 'Offer', '◐', 'offers']);
    nav.push(['/rubrics', '评分标准', '▦', 'rubrics']);
    if (['admin', 'recruiter', 'auditor'].includes(user.role)) nav.push(['/hiring-memory', 'Hiring Memory', '⌘', 'memory']);
    if (['admin', 'recruiter'].includes(user.role)) nav.push(['/billing', '账单与用量', '¥', 'billing']);
    if (['admin'].includes(user.role)) nav.push(['/settings', '企业设置', '⚙', 'settings']);
    if (['admin'].includes(user.role)) nav.push(['/identity', '身份与目录', '◎', 'identity']);
    if (['admin', 'recruiter'].includes(user.role)) nav.push(['/notifications', '通知发件箱', '✉', 'notifications']);
    if (user.isPlatformAdmin) nav.push(['/platform', '平台经营', '⌂', 'platform']);
    if (['admin', 'auditor'].includes(user.role)) nav.push(['/audit', '审计日志', '审', 'audit']);
  }
  return `
    <div class="shell">
      <aside class="sidebar">
        <div class="brand">
          <div class="brand-mark">IO</div>
          <div>
            <div class="brand-name">InterviewOS</div>
            <div class="brand-sub">AI Hiring OS · v3.0</div>
          </div>
        </div>
        <nav class="nav">
          ${nav.map(([href, label, ico, key]) => `<a href="${href}" data-link class="${active === key ? 'active' : ''}"><span class="nav-ico">${ico}</span>${esc(label)}</a>`).join('')}
        </nav>
        <div class="sidebar-foot">
          <div class="sidebar-user">
            <div class="avatar">${esc(initials(user.name))}</div>
            <div>
              <div class="name">${esc(user.name)}</div>
              <div class="role">${esc(ROLE_LABELS[user.role] || user.role)} · ${esc(user.tenantName)}</div>
            </div>
          </div>
          <button class="btn ghost sm btn-block" data-logout>退出登录</button>
        </div>
      </aside>
      <main class="main">
        <div class="topbar">
          <div class="topbar-title">${esc(state.config?.appName || 'InterviewOS AI Hiring OS')} · 本地试点</div>
          <div class="topbar-actions">
            ${providerBadge()}
            ${badge(ROLE_LABELS[user.role] || user.role, 'navy')}
          </div>
        </div>
        <div class="page">${content}</div>
      </main>
    </div>`;
}

function providerBadge() {
  const ext = state.config?.external;
  if (!ext) return badge('配置未知', 'gray');
  if (ext.asrProvider === 'mock' || ext.llmProvider === 'mock') return badge('Mock 外部服务', 'gold');
  if (!ext.asrConfigured || !ext.llmConfigured) return badge('外部服务待配置', 'gold');
  return badge('外部服务已配置', 'teal');
}

function mockBanner() {
  const ext = state.config?.external;
  if (!ext) return '';
  if (ext.asrProvider === 'mock' || ext.llmProvider === 'mock') {
    return `<div class="banner"><span class="ico">!</span><div><b>当前使用 Mock 外部服务。</b> ASR=${esc(ext.asrProvider)}，LLM=${esc(ext.llmProvider)}。仅用于本地演示与流程验证，不要把真实候选人的录音当作“已真实转写”。配置真实供应商请见 <span class="mono">docs/CONFIGURATION.md</span>。</div></div>`;
  }
  if (!ext.asrConfigured || !ext.llmConfigured) {
    return `<div class="banner"><span class="ico">!</span><div><b>外部服务尚未完整配置。</b> ASR=${esc(ext.asrProvider)}（${ext.asrConfigured ? '已配置' : '缺少密钥/模型'}），LLM=${esc(ext.llmProvider)}（${ext.llmConfigured ? '已配置' : '缺少密钥/模型'}）。在补齐配置前，真实音频转写或 AI 评分会失败；失败状态会保留并可重试。</div></div>`;
  }
  return '';
}

function sessionRow(s) {
  const granted = s.consent ? ['record', 'transcribe', 'ai_evaluate'].filter((k) => s.consent[k]?.status === 'granted').length : 0;
  return `<tr>
    <td><a href="/sessions/${esc(s.id)}" data-link><span class="cell-main">${esc(s.candidate_name)}</span><span class="cell-sub">${esc(s.job_title)}</span></a></td>
    <td><span class="cell-main">${esc(s.title)}</span><span class="cell-sub">${esc(s.interviewer_name)}</span></td>
    <td>${esc(MODE_LABELS[s.mode] || s.mode)}</td>
    <td>${statusBadge(s.status)}</td>
    <td><span class="cell-main">${granted}/3</span><span class="cell-sub">${s.has_evaluation ? '已生成评分卡' : '未评估'}</span></td>
    <td>${fmtShort(s.created_at)}</td>
    <td><a class="btn sm" href="/sessions/${esc(s.id)}" data-link>进入</a></td>
  </tr>`;
}

async function renderLogin() {
  app.innerHTML = `
    <div class="auth-page">
      <div class="auth-card">
        <div class="auth-brand">
          <div class="brand-mark">IO</div>
          <div><div class="brand-name">InterviewOS</div><div class="brand-sub">AI Hiring OS</div></div>
        </div>
        <h1>让面试官留在对话里。</h1>
        <p class="lead">面试官侧的“证据闭环”：同意、采集、转录、证据化评分卡与人工复核。当前为本地试点版本。</p>
        <form class="auth-form" id="login-form">
          <div class="field"><label for="login-email">工作邮箱</label><input id="login-email" class="input" type="email" autocomplete="username" required placeholder="name@company.com" /></div>
          <div class="field"><label for="login-password">密码</label><input id="login-password" class="input" type="password" autocomplete="current-password" required /></div>
          <button class="btn primary lg btn-block" type="submit">登录</button>
        </form>
        <div class="auth-demo">
          <div class="title">本地演示账号（默认密码：DemoPass123!）</div>
          <div class="demo-grid">
            ${ROLE_ACCOUNTS.map(([email, role, label]) => `<button type="button" class="demo-btn" data-demo-email="${attr(email)}"><b>${esc(label)}</b><span>${esc(email)}</span></button>`).join('')}
          </div>
          <div class="auth-note">密码可由 <span class="mono">DEMO_PASSWORD</span> 修改。演示账号只用于本地验证，请勿用于真实生产环境。真实候选人数据需要完成同意、DPA 与供应商配置。<br/><a href="/careers" data-link>查看公开职位 / 投递</a></div>
        </div>
      </div>
    </div>`;
  document.querySelectorAll('[data-demo-email]').forEach((btn) => {
    btn.addEventListener('click', () => {
      document.getElementById('login-email').value = btn.dataset.demoEmail;
      document.getElementById('login-password').value = 'DemoPass123!';
      document.getElementById('login-password').focus();
    });
  });
  const form = document.getElementById('login-form');
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const button = form.querySelector('button[type="submit"]');
    button.disabled = true;
    button.textContent = '登录中…';
    try {
      const result = await api('/api/auth/login', {
        method: 'POST',
        body: JSON.stringify({
          email: document.getElementById('login-email').value.trim(),
          password: document.getElementById('login-password').value,
        }),
      });
      state.user = result.user;
      toast(`欢迎，${result.user.name}`, 'success');
      navigate(result.user.role === 'auditor' ? '/audit' : '/');
    } catch (error) {
      toast(error.message, 'error');
      button.disabled = false;
      button.textContent = '登录';
    }
  });
}

async function renderDashboard() {
  let data;
  try {
    data = await api('/api/dashboard');
  } catch (error) {
    authErrorMessage(error);
    return;
  }
  const canCreate = ['admin', 'recruiter'].includes(state.user.role);
  const counts = data.counts || {};
  const content = `
    <div class="hero">
      <div>
        <div class="eyebrow">AI Hiring OS · 本地试点</div>
        <h1>先拿到证据，再谈判断。</h1>
        <p>让候选人知道 AI 做什么；让面试官在面试后 10 分钟内完成有证据的评分卡；让 AI 只做草稿，不做录用决定。</p>
      </div>
      <div class="hero-side">
        ${canCreate ? '<button class="btn" id="new-session">＋ 新建面试</button>' : ''}
        <a class="btn ghost" href="/sessions" data-link>查看全部面试</a>
      </div>
    </div>
    ${mockBanner()}
    <div class="stat-grid">
      <div class="stat-card"><div class="n">${counts.total ?? 0}</div><div class="l">可见面试</div><div class="h">当前租户 / 当前角色</div></div>
      <div class="stat-card"><div class="n">${counts.awaiting_consent ?? 0}</div><div class="l">待候选人同意</div><div class="h">先同意，后采集</div></div>
      <div class="stat-card"><div class="n">${counts.review ?? 0}</div><div class="l">待人工复核</div><div class="h">AI 草稿不是最终结果</div></div>
      <div class="stat-card"><div class="n">${counts.completed ?? 0}</div><div class="l">已完成</div><div class="h">含人工提交 / 手动模式</div></div>
    </div>
    <div class="panel">
      <div class="panel-head"><div><h2>最近的面试</h2><div class="sub">优先处理待同意、待复核的会话。</div></div></div>
      ${data.recent?.length ? `<div class="table-wrap"><table><thead><tr><th>候选人</th><th>会话</th><th>方式</th><th>状态</th><th>同意 / 评分</th><th>创建</th><th></th></tr></thead><tbody>${data.recent.map(sessionRow).join('')}</tbody></table></div>` : `<div class="empty-state"><div class="big">◌</div><div>还没有面试会话。</div>${canCreate ? '<button class="btn primary" id="empty-new-session">创建第一场面试</button>' : ''}</div>`}
    </div>
    <div class="grid-3">
      <div class="card" style="padding:16px"><div class="eyebrow">原则 01</div><div class="strong">Presence over instrumentation</div><p class="small muted" style="margin-top:6px">AI 只在候选人同意后整理证据，不在面试中抢话、不自动提问。</p></div>
      <div class="card" style="padding:16px"><div class="eyebrow">原则 02</div><div class="strong">Human judgment, machine evidence</div><p class="small muted" style="margin-top:6px">评分卡必须人工确认后提交；系统不输出录用/淘汰结论。</p></div>
      <div class="card" style="padding:16px"><div class="eyebrow">原则 03</div><div class="strong">Transparent by design</div><p class="small muted" style="margin-top:6px">候选人可分目的同意、拒绝或撤回；拒绝不阻止面试。</p></div>
    </div>`;
  app.innerHTML = shell('dashboard', content);
  document.querySelectorAll('#new-session, #empty-new-session').forEach((btn) => btn.addEventListener('click', openNewSessionModal));
}

async function openNewSessionModal() {
  let rubrics;
  let users;
  try {
    const [r, u] = await Promise.all([api('/api/rubrics'), api('/api/users')]);
    rubrics = r.rubrics;
    users = u.users;
  } catch (error) {
    toast(error.message, 'error');
    return;
  }
  if (!rubrics.length) {
    toast('当前租户没有评分标准，请先配置 rubric。', 'error');
    return;
  }
  const canAssign = ['admin', 'recruiter'].includes(state.user.role);
  const interviewerOptions = users.filter((u) => ['admin', 'recruiter', 'interviewer'].includes(u.role));
  modalRoot.innerHTML = `
    <div class="modal-backdrop" id="session-modal">
      <div class="modal" role="dialog" aria-modal="true" aria-labelledby="session-modal-title">
        <div class="modal-head">
          <div><h2 id="session-modal-title">新建面试</h2><div class="sub">会先生成候选人同意链接；未取得同意前不能采集或调用 AI。</div></div>
          <button class="modal-close" type="button" data-close-modal aria-label="关闭">×</button>
        </div>
        <div class="modal-body">
          <form id="new-session-form" class="form-grid">
            <div class="field full"><label for="ns-title">会话标题（可选）</label><input class="input" id="ns-title" placeholder="例如：高级后端工程师 · 一面" /></div>
            <div class="field"><label for="ns-candidate">候选人姓名</label><input class="input" id="ns-candidate" required /></div>
            <div class="field"><label for="ns-email">候选人邮箱（可选）</label><input class="input" id="ns-email" type="email" /></div>
            <div class="field"><label for="ns-job">岗位</label><input class="input" id="ns-job" required placeholder="例如：高级后端工程师" /></div>
            <div class="field"><label for="ns-mode">面试方式</label><select class="select" id="ns-mode"><option value="video">视频面试</option><option value="onsite">现场面试</option><option value="phone" disabled>电话桥（V1.1）</option></select></div>
            <div class="field"><label for="ns-rubric">评分标准</label><select class="select" id="ns-rubric">${rubrics.map((r) => `<option value="${attr(r.id)}">${esc(r.name)} · ${esc(r.version)}</option>`).join('')}</select></div>
            ${canAssign ? `<div class="field"><label for="ns-interviewer">面试官</label><select class="select" id="ns-interviewer">${interviewerOptions.map((u) => `<option value="${attr(u.id)}" ${u.id === state.user.id ? 'selected' : ''}>${esc(u.name)} · ${esc(ROLE_LABELS[u.role] || u.role)}</option>`).join('')}</select></div>` : ''}
            <div class="field"><label for="ns-scheduled">计划时间（可选）</label><input class="input" id="ns-scheduled" type="datetime-local" /></div>
            <div class="form-actions full"><button class="btn" type="button" data-close-modal>取消</button><button class="btn primary" type="submit">创建并生成同意链接</button></div>
          </form>
        </div>
      </div>
    </div>`;
  modalRoot.querySelectorAll('[data-close-modal]').forEach((btn) => btn.addEventListener('click', closeModal));
  document.getElementById('session-modal').addEventListener('click', (e) => { if (e.target.id === 'session-modal') closeModal(); });
  document.getElementById('new-session-form').addEventListener('submit', async (event) => {
    event.preventDefault();
    const body = {
      title: document.getElementById('ns-title').value.trim(),
      candidate_name: document.getElementById('ns-candidate').value.trim(),
      candidate_email: document.getElementById('ns-email').value.trim(),
      job_title: document.getElementById('ns-job').value.trim(),
      mode: document.getElementById('ns-mode').value,
      rubric_id: document.getElementById('ns-rubric').value,
      interviewer_id: canAssign ? document.getElementById('ns-interviewer').value : state.user.id,
      scheduled_at: document.getElementById('ns-scheduled').value || null,
    };
    try {
      const session = await api('/api/sessions', { method: 'POST', body: JSON.stringify(body) });
      closeModal();
      toast('面试已创建，请把同意链接发给候选人。', 'success');
      navigate(`/sessions/${session.id}`);
    } catch (error) {
      toast(error.message, 'error');
    }
  });
  document.getElementById('ns-candidate').focus();
}

function closeModal() {
  modalRoot.innerHTML = '';
}

async function renderSessions() {
  const params = new URLSearchParams(location.search);
  const status = params.get('status') || '';
  let data;
  try {
    data = await api(`/api/sessions${status ? `?status=${encodeURIComponent(status)}` : ''}`);
  } catch (error) {
    authErrorMessage(error);
    return;
  }
  const canCreate = ['admin', 'recruiter'].includes(state.user.role);
  const filters = [['', '全部'], ['awaiting_consent', '待同意'], ['ready', '可采集'], ['processing', '处理中'], ['transcript_ready', '待评估'], ['review', '待复核'], ['failed', '失败待重试'], ['completed', '已完成'], ['manual', '手动模式']];
  const content = `
    <div class="page-head">
      <div><div class="eyebrow">Sessions</div><h1>面试会话</h1><div class="sub">按角色和租户隔离；面试官只能看到自己参与的场次。</div></div>
      ${canCreate ? '<div class="actions"><button class="btn primary" id="new-session">＋ 新建面试</button></div>' : ''}
    </div>
    ${mockBanner()}
    <div class="chips">${filters.map(([key, label]) => `<a href="/sessions${key ? `?status=${key}` : ''}" data-link class="chip ${status === key ? 'active' : ''}">${esc(label)}</a>`).join('')}</div>
    ${data.sessions.length ? `<div class="table-wrap"><table><thead><tr><th>候选人</th><th>会话</th><th>方式</th><th>状态</th><th>同意 / 评分</th><th>创建</th><th></th></tr></thead><tbody>${data.sessions.map(sessionRow).join('')}</tbody></table></div>` : `<div class="empty-state"><div class="big">◌</div><div>这个筛选条件下还没有会话。</div>${canCreate ? '<button class="btn primary" id="empty-new-session">创建面试</button>' : ''}</div>`}`;
  app.innerHTML = shell('sessions', content);
  document.querySelectorAll('#new-session, #empty-new-session').forEach((btn) => btn.addEventListener('click', openNewSessionModal));
}

function renderErrorPage(title, message) {
  app.innerHTML = shell('dashboard', `<div class="panel"><div class="page-head"><div><div class="eyebrow">Request failed</div><h1>${esc(title)}</h1></div></div><p class="muted">${esc(message)}</p><div class="actions" style="margin-top:16px"><a class="btn" href="/" data-link>返回概览</a></div></div>`);
}

function scopeSummary(scope) {
  return `<div class="scope"><div class="label">${esc(scope.label)}</div><div class="status">${scopeStatusBadge(scope.status)}</div><div class="meta">${scope.method ? `渠道：${esc(scope.method)}` : '未收到候选人选择'}</div></div>`;
}

function stepClass(session, index) {
  const s = session.status;
  const done = {
    1: ['ready', 'processing', 'transcript_ready', 'review', 'completed', 'manual', 'consent_revoked'].includes(s),
    2: Boolean(session.audio || session.transcript) || ['transcript_ready', 'review', 'completed'].includes(s),
    3: Boolean(session.evaluation),
    4: ['completed'].includes(s),
    5: ['completed'].includes(s),
  };
  const failedStage = s === 'failed' ? session.last_error_stage : null;
  const current = {
    1: s === 'awaiting_consent',
    2: ['ready', 'processing'].includes(s) || failedStage === 'transcribe',
    3: s === 'transcript_ready' || failedStage === 'evaluate',
    4: s === 'review',
    5: false,
  };
  return done[index] ? 'done' : current[index] ? 'current' : '';
}

function stepper(session) {
  const items = [
    [1, '告知 / 同意'], [2, '采集 / 转录'], [3, 'AI 评估'], [4, '人工复核'], [5, '提交'],
  ];
  return `<div class="stepper">${items.map(([n, label]) => `<div class="step ${stepClass(session, n)}"><span class="num">${n}</span>${esc(label)}</div>`).join('')}</div>`;
}

function transcriptHtml(session) {
  if (!session.transcript) {
    const hint = session.can_edit ? '上传音频或使用演示转录开始。' : '当前没有可查看的转录。';
    return `<div class="empty-state"><div class="big">∿</div><div>还没有转录。${esc(hint)}</div></div>`;
  }
  if (session.transcript.provider?.startsWith('mock')) {
    return `<div class="banner"><span class="ico">!</span><div><b>演示转录（${esc(session.transcript.provider)}）。</b> 这不是录音的真实转写；配置真实 ASR 后请重新转写。</div></div>` + segmentsHtml(session);
  }
  return segmentsHtml(session);
}

function segmentsHtml(session) {
  return `<div class="transcript">${session.transcript.segments.map((seg) => `<div class="segment ${seg.speaker === 'interviewer' ? 'interviewer' : ''}"><div class="seg-head"><span class="seg-speaker ${seg.speaker === 'candidate' ? 'candidate' : ''}">${speakerLabel(seg.speaker)}</span><span>${fmtTime(seg.start_ms)} – ${fmtTime(seg.end_ms)}${seg.confidence != null ? ` · ${Math.round(seg.confidence * 100)}%` : ''}</span></div><div class="seg-text">${esc(seg.text)}</div></div>`).join('')}</div>`;
}

function evaluationHtml(session) {
  const ev = session.evaluation;
  if (!ev) {
    return `<div class="empty-state"><div class="big">✧</div><div>还没有评分卡。确认转录后生成 AI 草稿，再由人工逐项复核。</div></div>`;
  }
  const draft = ev.status === 'draft';
  const canEdit = session.can_edit && draft;
  const items = ev.items.map((item) => {
    const evidence = item.evidence?.length ? `<div class="evidence-list">${item.evidence.map((e) => `<div class="evidence"><div class="meta">${speakerLabel(e.speaker)} · ${fmtTime(e.start_ms)} – ${fmtTime(e.end_ms)}</div>“${esc(e.quote)}”</div>`).join('')}</div>` : `<div class="missing">未找到可定位证据，请人工补充或标记“证据不足”。</div>`;
    const missing = item.missing?.length ? `<div class="missing">缺口：${esc(item.missing.join('；'))}</div>` : '';
    const review = item.reviewed ? badge('已复核', 'green') : badge('待复核', 'gold');
    const aiScore = item.score == null ? '证据不足' : `${item.score} / 5`;
    const humanOptions = ['1', '2', '3', '4', '5'].map((n) => `<option value="${n}" ${String(item.human_score ?? item.score ?? '') === n ? 'selected' : ''}>${n} 分</option>`).join('');
    const form = canEdit ? `<div class="item-form">
        <div class="field"><label for="hs-${esc(item.id)}">人工评分</label><select id="hs-${esc(item.id)}" class="select" data-human-score><option value="" ${item.human_score == null ? 'selected' : ''}>证据不足 / 未评分</option>${humanOptions}</select></div>
        <div class="field"><label for="hn-${esc(item.id)}">人工说明</label><textarea id="hn-${esc(item.id)}" class="textarea" data-human-note placeholder="为什么同意或修改这个分数？">${esc(item.human_note || '')}</textarea></div>
        <div class="field"><label for="he-${esc(item.id)}">人工证据引文（可选，必须逐字来自转录）</label><input id="he-${esc(item.id)}" class="input" data-human-evidence placeholder="例如：我先把延迟拆成采集、计算、查询三段" /></div>
        <div class="field"><label>复核确认</label><label class="check"><input type="checkbox" data-reviewed ${item.reviewed ? 'checked' : ''} /> 我已阅读证据并确认该评分</label></div>
        <div class="item-foot" style="grid-column:1/-1"><span class="review-state ${item.reviewed ? 'done' : 'pending'}">${item.reviewed ? '已复核' : '待复核'}</span><button class="btn teal" type="button" data-save-item="${attr(item.id)}">保存复核</button></div>
      </div>` : `<div class="item-foot"><span class="review-state ${item.reviewed ? 'done' : 'pending'}">${item.reviewed ? '已复核' : '待复核'}</span>${item.human_note ? `<span class="small muted">人工说明：${esc(item.human_note)}</span>` : ''}</div>`;
    return `<div class="item-card" data-item-card="${attr(item.id)}">
      <div class="item-head"><div><div class="item-title">${esc(item.title)}</div><div class="item-sub">${esc(item.competency)}</div></div><div class="row">${review}<span class="score-pill">AI 草稿 ${esc(aiScore)} · 置信度 ${item.confidence == null ? '—' : `${Math.round(item.confidence * 100)}%`}</span></div></div>
      <div class="item-body">
        <div class="small muted">${esc(item.summary || '')}</div>
        ${evidence}
        ${missing}
        ${form}
      </div>
    </div>`;
  }).join('');
  return `<div class="eval-summary"><div class="row" style="justify-content:space-between"><div><b>${ev.status === 'submitted' ? '人工已提交' : 'AI 草稿 · 待人工复核'}</b><div class="small muted" style="margin-top:3px">${esc(ev.summary || '')}</div></div><div class="row">${badge(ev.recommendation === 'insufficient_evidence' ? '部分证据不足' : '未输出录用建议', 'navy')}${badge(`v${ev.evaluator_version}`, 'gray')}</div></div></div>${items}${canEdit ? `<div class="actions" style="margin-top:14px"><button class="btn primary" type="button" id="submit-evaluation">提交评分卡（人工最终）</button><span class="small muted">提交前必须逐项确认；系统不生成录用/淘汰结论。</span></div>` : ''}`;
}

async function renderSessionDetail(sessionId) {
  let session;
  try {
    session = await api(`/api/sessions/${encodeURIComponent(sessionId)}`);
  } catch (error) {
    if (error.status === 401) { authErrorMessage(error); return; }
    renderErrorPage('无法打开会话', error.message);
    return;
  }
  const canEdit = session.can_edit;
  const consent = session.consent_detail || [];
  const consentGranted = consent.filter((s) => s.status === 'granted');
  const refusedAll = consent.length > 0 && consent.every((s) => s.status === 'refused');
  const revokedAll = consent.length > 0 && consent.every((s) => s.status === 'revoked');
  const canRecord = consent.some((s) => s.scope === 'record' && s.status === 'granted');
  const canTranscribe = consent.some((s) => s.scope === 'transcribe' && s.status === 'granted');
  const canEvaluate = consent.some((s) => s.scope === 'ai_evaluate' && s.status === 'granted');
  const hasTranscript = Boolean(session.transcript);
  const hasEvaluation = Boolean(session.evaluation);
  const failedTranscribe = session.status === 'failed' && session.last_error_stage === 'transcribe';
  const failedEvaluate = session.status === 'failed' && session.last_error_stage === 'evaluate';
  const canUpload = canEdit && canRecord && !hasEvaluation && (['ready', 'processing', 'transcript_ready'].includes(session.status) || failedTranscribe);
  const canDemo = canEdit && canTranscribe && !hasEvaluation && (['ready', 'processing'].includes(session.status) || failedTranscribe) && state.config?.demoEndpoints;
  const canGenerate = canEdit && canEvaluate && hasTranscript && !hasEvaluation && (['transcript_ready', 'review'].includes(session.status) || failedEvaluate);
  const canRetryTranscribe = canEdit && canTranscribe && Boolean(session.audio) && failedTranscribe;
  const canManual = canEdit && !hasTranscript && !hasEvaluation && ['awaiting_consent', 'manual', 'consent_revoked'].includes(session.status);
  const content = `
    <a class="back-link" href="/sessions" data-link>← 面试列表</a>
    <div class="detail-head">
      <div>
        <div class="eyebrow">${esc(MODE_LABELS[session.mode] || session.mode)} · ${esc(ROLE_LABELS[state.user.role] || state.user.role)}</div>
        <h1 class="detail-title">${esc(session.candidate_name)} · ${esc(session.job_title)}</h1>
        <div class="detail-meta"><span>面试官 <b>${esc(session.interviewer_name)}</b></span><span>创建 <b>${fmtDate(session.created_at)}</b></span><span>评分标准 <b>${esc(session.rubric_name)} · ${esc(session.rubric_version)}</b></span></div>
        <div class="row" style="margin-top:8px">${statusBadge(session.status)} ${session.manual_notes ? badge('已填写手动记录', 'gray') : ''}</div>
      </div>
      <div class="actions">
        ${session.can_edit && session.evaluation ? `<a class="btn sm" href="/api/sessions/${esc(session.id)}/export?format=csv">导出 CSV</a><a class="btn sm" href="/api/sessions/${esc(session.id)}/export?format=json">导出 JSON</a><button class="btn sm" data-print>打印 / 另存 PDF</button>` : ''}
        <button class="btn sm" data-refresh>刷新</button>
      </div>
    </div>
    ${mockBanner()}
    ${session.last_error ? `<div class="banner" style="border-color:#f6c8c8;background:var(--red-soft);color:#7f1d1d"><span class="ico">!</span><div><b>处理失败（${session.last_error_stage === 'evaluate' ? 'AI 评估' : '转录'}）。</b> ${esc(session.last_error)} <span class="small">已上传音频/已生成转录不会丢失，可在对应步骤重试。</span></div></div>` : ''}
    ${stepper(session)}
    <div class="panel consent-panel">
      <div class="panel-head"><div><h2>1 · 候选人知情与同意</h2><div class="sub">分目的授权；可拒绝、可撤回。未同意前不得采集或调用 AI。</div></div>${session.can_edit && session.candidate_link ? `<div class="actions"><button class="btn sm" data-copy="${attr(session.candidate_link)}">复制同意链接</button><button class="btn sm ghost" id="rotate-link">重新生成</button></div>` : ''}</div>
      <div class="consent-grid">${consent.map(scopeSummary).join('')}</div>
      ${session.can_edit && session.candidate_link ? `<div class="link-box"><code>${esc(session.candidate_link)}</code></div><div class="small muted" style="margin-top:6px">链接有效期至 ${fmtDate(session.consent_token_expires_at)}。候选人打开后自行选择，不需要登录。</div>` : ''}
      ${!consentGranted.length && canEdit ? `<div class="banner" style="margin-top:12px"><span class="ico">!</span><div>${refusedAll ? '候选人已拒绝采集；当前为无 AI 手动模式，不会录音、转写或生成评分卡。可完成手动记录。' : revokedAll ? '候选人已撤回全部同意；此前采集的音频、转录与评分卡已删除。' : '尚未收到候选人同意。可以复制链接让候选人填写；如果候选人拒绝，将进入手动模式。'}</div></div>` : ''}
    </div>
    ${canManual ? `<div class="panel"><div class="panel-head"><div><h2>无 AI 手动流程</h2><div class="sub">候选人拒绝、撤回或不便授权时，可不采集、不转写、不生成 AI 评分卡，由面试官手动记录。</div></div></div><textarea id="manual-notes" class="textarea" style="min-height:110px" placeholder="手动记录面试要点……">${esc(session.manual_notes || '')}</textarea><div class="actions" style="margin-top:10px"><button class="btn primary" type="button" data-manual-complete>完成手动记录</button></div></div>` : ''}
    <div class="panel capture-panel">
      <div class="panel-head"><div><h2>2 · 采集与转录</h2><div class="sub">Evidence Core：桌面/现场录音先落盘，再由 ASR 转写；当前只支持视频/现场。</div></div></div>
      ${session.audio ? `<div class="row" style="margin-bottom:10px"><span class="small muted">已上传：${esc(session.audio.filename)}（${fmtBytes(session.audio.size)}）</span><audio controls preload="none" src="/api/sessions/${esc(session.id)}/audio?ts=${Date.now()}" style="max-width:100%;height:36px"></audio></div>` : ''}
      ${canEdit ? `<div class="row"><input type="file" id="audio-file" accept="audio/*,video/*" /><button class="btn primary" id="upload-transcribe" ${canUpload ? '' : 'disabled'}>${failedTranscribe ? '重新上传并转写' : '上传并转写'}</button>${canRetryTranscribe ? '<button class="btn" id="retry-transcribe">重试转写</button>' : ''}${canDemo ? '<button class="btn teal" id="demo-transcribe">使用演示转录</button>' : ''}</div><div class="small muted" style="margin-top:6px">${canUpload ? '上传后自动调用 ASR；真实录音请先配置外部 ASR。' : '当前状态不能上传：请先取得同意，或评分卡已存在。'}${canDemo ? ' “演示转录”只适用于流程验证。' : ''}</div>` : ''}
      <div class="divider"></div>
      <div class="row" style="justify-content:space-between"><div><b>当前转录</b>${session.transcript ? `<span class="small muted" style="margin-left:8px">${esc(session.transcript.provider)} · v${session.transcript.version} · ${session.transcript.segments.length} 段</span>` : ''}</div>${session.transcript && canEdit ? '<span class="small muted">转写由 ASR 生成，人工可在评分卡中修改证据</span>' : ''}</div>
      <div style="margin-top:10px">${transcriptHtml(session)}</div>
    </div>
    <div class="panel">
      <div class="panel-head"><div><h2>3 · 证据化评分卡</h2><div class="sub">AI 只输出带证据的草稿；最终由人复核。证据引文必须能在转录中逐字定位。</div></div>${hasEvaluation ? `<div class="actions">${badge(session.evaluation.status === 'draft' ? '待复核' : '已提交', session.evaluation.status === 'draft' ? 'gold' : 'green')}</div>` : ''}</div>
      ${!hasEvaluation && canGenerate ? `<div class="actions" style="margin-bottom:12px"><button class="btn primary" id="generate-evaluation">${failedEvaluate ? '重试生成 AI 评分草稿' : '生成 AI 评分草稿'}</button><span class="small muted">需要候选人已同意 AI 评估。生成后逐项人工确认才能提交。</span></div>` : ''}
      ${canEdit ? `<div class="actions" style="margin-bottom:12px"><button class="btn" id="brief-btn">生成 AI Candidate Brief</button><span class="small muted">Review Agent：证据、缺口、追问；不做录用决定。</span></div>` : ''}
      <div id="brief-result"></div>
      ${!hasEvaluation && !canGenerate ? `<div class="banner"><span class="ico">!</span><div>${canEvaluate ? '请先完成转录，再生成评估。' : refusedAll ? '候选人已拒绝 AI 采集；当前不能生成评分卡。' : revokedAll ? '候选人已撤回全部同意；当前不能生成评分卡。' : '候选人尚未同意 AI 评估；当前不能生成评分卡。'}</div></div>` : ''}
      ${evaluationHtml(session)}
    </div>
    ${session.audit?.length ? `<div class="panel audit-panel"><div class="panel-head"><div><h2>操作记录</h2><div class="sub">仅管理员/招聘官可见；审计日志不可修改。</div></div></div><div class="audit-list">${session.audit.map(auditRow).join('')}</div></div>` : ''}
  `;
  app.innerHTML = shell('sessions', content);
  document.getElementById('brief-btn')?.addEventListener('click', async () => {
    const button = document.getElementById('brief-btn');
    button.disabled = true;
    button.textContent = 'AI 正在整理证据…';
    try {
      const brief = await api(`/api/sessions/${encodeURIComponent(session.id)}/brief`, { method: 'POST', body: '{}' });
      const target = document.getElementById('brief-result');
      const bundle = brief.bundle || {};
      target.innerHTML = `<div class="panel" style="background:#fbfcfe"><div class="panel-head"><div><h2>AI Candidate Brief</h2><div class="sub">${esc(brief.provider)} / ${esc(brief.model)} · run ${esc(brief.run_id)} · 需要人工复核</div></div>${badge('待人工复核', 'gold')}</div><p>${esc(bundle.summary || '')}</p><div class="evidence-list">${(bundle.highlights || []).map((item) => `<div class="evidence"><div class="meta">${esc(item.label)}</div><div>“${esc(item.quote)}”</div></div>`).join('')}</div>${(bundle.gaps || []).length ? `<div class="banner"><span class="ico">!</span><div><b>证据缺口：</b>${bundle.gaps.map(esc).join('；')}</div></div>` : ''}<div class="small muted">建议追问</div><ol>${(bundle.followups || []).map((item) => `<li>${esc(item.question)}</li>`).join('')}</ol></div>`;
      toast('AI Candidate Brief 已生成，请人工复核', 'success');
      button.disabled = false;
      button.textContent = '重新生成 AI Candidate Brief';
    } catch (error) {
      toast(error.message, 'error');
      button.disabled = false;
      button.textContent = '生成 AI Candidate Brief';
    }
  });
  document.querySelectorAll('[data-print]').forEach((btn) => btn.addEventListener('click', () => window.print()));
  document.querySelectorAll('[data-refresh]').forEach((btn) => btn.addEventListener('click', () => render()));
  document.getElementById('rotate-link')?.addEventListener('click', async () => {
    if (!window.confirm('重新生成会作废旧链接，候选人需要用新链接再次确认。继续？')) return;
    try { await api(`/api/sessions/${session.id}/consent-link`, { method: 'POST' }); toast('已生成新链接', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  });
  document.getElementById('upload-transcribe')?.addEventListener('click', async () => {
    const file = document.getElementById('audio-file').files[0];
    if (!file) { toast('请选择音频文件', 'error'); return; }
    const button = document.getElementById('upload-transcribe');
    button.disabled = true;
    button.textContent = '上传中…';
    try {
      const response = await fetch(`/api/sessions/${encodeURIComponent(session.id)}/audio?filename=${encodeURIComponent(file.name)}`, {
        method: 'POST', credentials: 'same-origin', headers: { 'Content-Type': file.type || 'application/octet-stream' }, body: file,
      });
      const text = await response.text();
      let data; try { data = JSON.parse(text); } catch { data = {}; }
      if (!response.ok) throw new Error(data?.error?.message || `上传失败（${response.status}）`);
      button.textContent = '转写中…';
      await api(`/api/sessions/${encodeURIComponent(session.id)}/transcribe`, { method: 'POST' });
      toast('音频已上传并完成转写', 'success');
      await render();
    } catch (error) {
      toast(error.message, 'error');
      button.disabled = false;
      button.textContent = '上传并转写';
      await render();
    }
  });
  document.getElementById('retry-transcribe')?.addEventListener('click', async () => {
    const button = document.getElementById('retry-transcribe');
    button.disabled = true;
    button.textContent = '重试中…';
    try { await api(`/api/sessions/${encodeURIComponent(session.id)}/transcribe`, { method: 'POST' }); toast('重试转写成功', 'success'); await render(); } catch (error) { toast(error.message, 'error'); await render(); }
  });
  document.getElementById('demo-transcribe')?.addEventListener('click', async () => {
    const button = document.getElementById('demo-transcribe');
    button.disabled = true;
    button.textContent = '生成中…';
    try { await api(`/api/sessions/${session.id}/demo-transcribe`, { method: 'POST' }); toast('演示转录已生成（Mock，不可当作真实转写）', 'success'); await render(); } catch (error) { toast(error.message, 'error'); button.disabled = false; button.textContent = '使用演示转录'; }
  });
  document.getElementById('generate-evaluation')?.addEventListener('click', async () => {
    const button = document.getElementById('generate-evaluation');
    button.disabled = true;
    button.textContent = '生成中…';
    try { await api(`/api/sessions/${session.id}/evaluate`, { method: 'POST' }); toast('AI 草稿已生成，请逐项人工复核', 'success'); await render(); } catch (error) { toast(error.message, 'error'); button.disabled = false; button.textContent = '生成 AI 评分草稿'; }
  });
  document.querySelectorAll('[data-save-item]').forEach((button) => {
    button.addEventListener('click', async () => {
      const itemId = button.dataset.saveItem;
      const card = button.closest('.item-card');
      const scoreValue = card.querySelector('[data-human-score]')?.value ?? '';
      const body = {
        human_score: scoreValue === '' ? null : Number(scoreValue),
        human_note: card.querySelector('[data-human-note]')?.value || '',
        human_evidence_quote: card.querySelector('[data-human-evidence]')?.value || '',
        reviewed: Boolean(card.querySelector('[data-reviewed]')?.checked),
      };
      button.disabled = true;
      try {
        await api(`/api/evaluations/${session.evaluation.id}/items/${encodeURIComponent(itemId)}`, { method: 'PATCH', body: JSON.stringify(body) });
        toast('已保存该评分项', 'success');
        await render();
      } catch (error) { toast(error.message, 'error'); button.disabled = false; }
    });
  });
  document.getElementById('submit-evaluation')?.addEventListener('click', async () => {
    if (!window.confirm('提交后评分卡不可再修改，且这是人工最终结果。继续？')) return;
    try {
      await api(`/api/evaluations/${session.evaluation.id}/submit`, { method: 'POST' });
      toast('评分卡已提交', 'success');
      await render();
    } catch (error) { toast(error.message, 'error'); }
  });
  document.querySelector('[data-manual-complete]')?.addEventListener('click', async () => {
    const notes = document.getElementById('manual-notes').value;
    try { await api(`/api/sessions/${session.id}/manual`, { method: 'POST', body: JSON.stringify({ notes }) }); toast('已记录手动结果', 'success'); await render(); } catch (error) { toast(error.message, 'error'); }
  });
}

function rubricCanManage() {
  return ['admin', 'recruiter'].includes(state.user.role);
}

function compBuilderHtml(comp = {}, index = 0) {
  const anchors = comp.anchors || {};
  const anchorInputs = [1, 2, 3, 4, 5].map((score) => `<div class="anchor-cell"><span class="score">${score} 分</span><textarea class="textarea input" data-anchor="${score}" placeholder="${score} 分行为锚点">${esc(anchors[score] || '')}</textarea></div>`).join('');
  return `<div class="rubric-comp" data-rubric-comp>
    <div class="comp-head"><div class="comp-title">能力项 <span data-comp-index>${index + 1}</span></div><button class="btn sm ghost" type="button" data-remove-comp>移除</button></div>
    <div class="comp-grid">
      <div class="field"><label>Key（小写/下划线）</label><input class="input" data-r-key value="${attr(comp.key || '')}" placeholder="problem_solving" /></div>
      <div class="field"><label>标题</label><input class="input" data-r-title value="${attr(comp.title || '')}" placeholder="问题拆解与解决" /></div>
      <div class="field full"><label>说明</label><input class="input" data-r-desc value="${attr(comp.description || '')}" placeholder="这个能力项具体看什么？" /></div>
      <div class="field full"><label>关键词（逗号分隔，仅用于 Mock/检索辅助）</label><input class="input" data-r-keywords value="${attr((comp.keywords || []).join('，'))}" placeholder="拆解，根因，验证" /></div>
    </div>
    <div class="anchor-grid">${anchorInputs}</div>
  </div>`;
}

async function openRubricModal(sourceId = null) {
  const isVersion = Boolean(sourceId);
  let source = null;
  try {
    if (sourceId) source = await api(`/api/rubrics/${encodeURIComponent(sourceId)}`);
  } catch (error) {
    toast(error.message, 'error');
    return;
  }
  const comps = source?.competencies?.length ? source.competencies : [{}];
  modalRoot.innerHTML = `
    <div class="modal-backdrop" id="rubric-modal">
      <div class="modal wide" role="dialog" aria-modal="true" aria-labelledby="rubric-modal-title">
        <div class="modal-head"><div><h2 id="rubric-modal-title">${isVersion ? '创建评分标准新版本' : '新建评分标准'}</h2><div class="sub">${isVersion ? `基于 ${esc(source.name)} ${esc(source.version)} 复制；旧会话仍引用旧版本。` : '版本从 v1 开始；能力项需 1–5 分行为锚点。'}</div></div><button class="modal-close" type="button" data-close-modal aria-label="关闭">×</button></div>
        <div class="modal-body">
          <form id="rubric-form">
            <div class="form-grid">
              <div class="field"><label for="rubric-name">名称</label><input id="rubric-name" class="input" value="${attr(source?.name || '')}" required /></div>
              <div class="field"><label for="rubric-family">岗位族</label><input id="rubric-family" class="input" value="${attr(source?.job_family || '')}" required placeholder="例如：技术 / 销售 / 门店" /></div>
            </div>
            <div class="small muted" style="margin-top:8px">新版本号将自动递增；提交后不可原地修改旧版本，保证历史评分可追溯。</div>
            <div id="rubric-comps" style="margin-top:14px">${comps.map((comp, i) => compBuilderHtml(comp, i)).join('')}</div>
            <div class="actions" style="margin-top:10px"><button class="btn sm" type="button" id="rubric-add-comp">＋ 添加能力项</button><span class="small faint">最多 8 项</span></div>
            <div class="form-actions"><button class="btn" type="button" data-close-modal>取消</button><button class="btn primary" type="submit">${isVersion ? '保存为新版本' : '保存评分标准'}</button></div>
          </form>
        </div>
      </div>
    </div>`;
  const form = document.getElementById('rubric-form');
  const renumber = () => [...form.querySelectorAll('[data-rubric-comp]')].forEach((card, i) => { card.querySelector('[data-comp-index]').textContent = String(i + 1); });
  modalRoot.querySelectorAll('[data-close-modal]').forEach((btn) => btn.addEventListener('click', closeModal));
  document.getElementById('rubric-modal').addEventListener('click', (e) => { if (e.target.id === 'rubric-modal') closeModal(); });
  form.addEventListener('click', (e) => {
    if (e.target.closest('[data-remove-comp]')) {
      const cards = form.querySelectorAll('[data-rubric-comp]');
      if (cards.length <= 1) { toast('至少保留一个能力项', 'error'); return; }
      e.target.closest('[data-rubric-comp]').remove();
      renumber();
    }
  });
  document.getElementById('rubric-add-comp').addEventListener('click', () => {
    const cards = form.querySelectorAll('[data-rubric-comp]');
    if (cards.length >= 8) { toast('最多 8 个能力项', 'error'); return; }
    document.getElementById('rubric-comps').insertAdjacentHTML('beforeend', compBuilderHtml({}, cards.length));
    renumber();
  });
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const competencies = [...form.querySelectorAll('[data-rubric-comp]')].map((card) => ({
      key: card.querySelector('[data-r-key]').value.trim(),
      title: card.querySelector('[data-r-title]').value.trim(),
      description: card.querySelector('[data-r-desc]').value.trim(),
      keywords: card.querySelector('[data-r-keywords]').value.split(/[,，]/).map((x) => x.trim()).filter(Boolean),
      anchors: Object.fromEntries([1, 2, 3, 4, 5].map((n) => [n, card.querySelector(`[data-anchor="${n}"]`).value.trim()])),
    }));
    const body = {
      name: document.getElementById('rubric-name').value.trim(),
      job_family: document.getElementById('rubric-family').value.trim(),
      competencies,
    };
    const url = isVersion ? `/api/rubrics/${encodeURIComponent(sourceId)}/versions` : '/api/rubrics';
    try {
      const result = await api(url, { method: 'POST', body: JSON.stringify(body) });
      closeModal();
      toast(isVersion ? `已创建 ${result.version}` : '评分标准已创建', 'success');
      navigate(`/rubrics/${result.id}`);
    } catch (error) {
      toast(error.message, 'error');
    }
  });
}

async function renderRubrics() {
  let data;
  try { data = await api('/api/rubrics'); } catch (error) { authErrorMessage(error); return; }
  const canManage = rubricCanManage();
  const content = `
    <div class="page-head"><div><div class="eyebrow">Rubrics</div><h1>评分标准</h1><div class="sub">按岗位族沉淀能力项、1–5 分行为锚点与关键词；会话引用具体版本，旧评分卡可追溯。</div></div>${canManage ? '<div class="actions"><button class="btn primary" id="new-rubric">＋ 新建评分标准</button></div>' : ''}</div>
    ${mockBanner()}
    <div class="panel"><div class="rubric-list">${data.rubrics.length ? data.rubrics.map((r) => `<div class="rubric-row"><div><div class="name">${esc(r.name)} <span class="badge navy">${esc(r.version)}</span></div><div class="meta"><span>岗位族：${esc(r.job_family || '—')}</span><span>${r.competency_count} 个能力项</span><span>创建 ${fmtDate(r.created_at)}</span></div></div><div class="actions"><a class="btn sm" href="/rubrics/${esc(r.id)}" data-link>查看</a>${canManage ? `<button class="btn sm teal" type="button" data-new-version="${attr(r.id)}">复制为新版本</button>` : ''}</div></div>`).join('') : '<div class="empty-state">还没有评分标准。</div>'}</div></div>`;
  app.innerHTML = shell('rubrics', content);
  document.getElementById('new-rubric')?.addEventListener('click', () => openRubricModal());
  document.querySelectorAll('[data-new-version]').forEach((btn) => btn.addEventListener('click', () => openRubricModal(btn.dataset.newVersion)));
}

async function renderRubricDetail(rubricId) {
  let rubric;
  try { rubric = await api(`/api/rubrics/${encodeURIComponent(rubricId)}`); } catch (error) { if (error.status === 401) { authErrorMessage(error); return; } renderErrorPage('无法打开评分标准', error.message); return; }
  const canManage = rubricCanManage();
  const content = `
    <a class="back-link" href="/rubrics" data-link>← 评分标准</a>
    <div class="page-head"><div><div class="eyebrow">Rubric · ${esc(rubric.version)}</div><h1>${esc(rubric.name)}</h1><div class="sub">岗位族：${esc(rubric.job_family || '—')} · ${rubric.competencies.length} 个能力项 · 创建 ${fmtDate(rubric.created_at)}</div></div>${canManage ? `<div class="actions"><button class="btn primary" id="rubric-new-version">创建新版本</button></div>` : ''}</div>
    ${rubric.competencies.length ? rubric.competencies.map((comp) => `<div class="rubric-detail-comp"><h3>${esc(comp.title)}</h3><div class="key">${esc(comp.key)}</div><div class="desc">${esc(comp.description || '暂无说明')}</div><div class="row">${(comp.keywords || []).map((k) => `<span class="badge gray">${esc(k)}</span>`).join('')}</div><dl class="anchor-list">${[1, 2, 3, 4, 5].map((n) => `<dt>${n} 分</dt><dd>${esc(comp.anchors?.[n] || comp.anchors?.[String(n)] || '—')}</dd>`).join('')}</dl></div>`).join('') : '<div class="panel"><div class="empty-state">没有能力项。</div></div>'}`;
  app.innerHTML = shell('rubrics', content);
  document.getElementById('rubric-new-version')?.addEventListener('click', () => openRubricModal(rubric.id));
}

function auditMetaSummary(log) {
  const m = log.metadata || {};
  const bits = [];
  if (m.scopes) bits.push(`范围 ${m.scopes.join('/')}`);
  if (m.mode) bits.push(`方式 ${MODE_LABELS[m.mode] || m.mode}`);
  if (m.rubric_id) bits.push(`评分标准 ${m.rubric_id}`);
  if (m.provider) bits.push(`供应商 ${m.provider}`);
  if (m.filename) bits.push(`文件 ${m.filename}`);
  if (m.item_id) bits.push('评分项');
  if (m.format) bits.push(`格式 ${m.format}`);
  if (m.note) bits.push(`备注 ${m.note}`);
  if (m.days) bits.push(`保留 ${m.days} 天`);
  return bits.join(' · ');
}

function auditRow(log) {
  const label = AUDIT_LABELS[log.action] || log.action;
  const meta = auditMetaSummary(log);
  const raw = JSON.stringify(log.metadata || {});
  return `<div class="audit-row" title="${attr(raw)}"><div class="when">${fmtDate(log.created_at)}</div><div><div class="what">${esc(label)} <span class="small faint">${esc(log.action)}</span></div><div class="meta">${esc(log.entity_type)}${log.entity_id ? ` · ${esc(log.entity_id)}` : ''}${meta ? ` · ${esc(meta)}` : ''}</div></div><div class="actor">${esc(log.actor_type)}${log.actor_id ? ` · ${esc(log.actor_id)}` : ''}</div></div>`;
}

async function renderAudit() {
  const params = new URLSearchParams(location.search);
  const action = params.get('action') || '';
  const session = params.get('session') || '';
  const query = new URLSearchParams({ limit: '200' });
  if (action) query.set('action', action);
  if (session) query.set('session', session);
  let data;
  try { data = await api(`/api/audit?${query.toString()}`); } catch (error) {
    if (error.status === 401) { authErrorMessage(error); return; }
    renderErrorPage('无法查看审计日志', error.message);
    return;
  }
  const exportQuery = new URLSearchParams();
  if (action) exportQuery.set('action', action);
  const exportHref = `/api/audit/export${exportQuery.toString() ? `?${exportQuery.toString()}` : ''}`;
  const content = `
    <div class="page-head"><div><div class="eyebrow">Audit</div><h1>审计日志</h1><div class="sub">同意、会话、音频、评分、Agent 与平台操作均为只追加记录；仅管理员/审计员可查看。</div></div></div>
    ${mockBanner()}
    <form class="panel" id="audit-filter" style="display:flex;gap:10px;flex-wrap:wrap;align-items:flex-end">
      <div class="field"><label for="audit-action">动作前缀</label><input class="input" id="audit-action" value="${attr(action)}" placeholder="如 session / agent / platform" /></div>
      <div class="field"><label for="audit-session">实体 ID</label><input class="input" id="audit-session" value="${attr(session)}" placeholder="会话或实体 ID" /></div>
      <button class="btn" type="submit">筛选</button>
      <a class="btn" href="/audit" data-link>重置</a>
      <a class="btn primary" href="${attr(exportHref)}">导出 CSV</a>
      <span class="small muted">共 ${data.logs.length} 条（最多 200 条）</span>
    </form>
    <div class="panel"><div class="audit-list">${data.logs.length ? data.logs.map(auditRow).join('') : '<div class="empty-state">还没有审计记录。</div>'}</div></div>`;
  app.innerHTML = shell('audit', content);
  document.getElementById('audit-filter')?.addEventListener('submit', (event) => {
    event.preventDefault();
    const next = new URLSearchParams();
    const nextAction = document.getElementById('audit-action').value.trim();
    const nextSession = document.getElementById('audit-session').value.trim();
    if (nextAction) next.set('action', nextAction);
    if (nextSession) next.set('session', nextSession);
    navigate(`/audit${next.toString() ? `?${next.toString()}` : ''}`);
  });
}

async function renderConsent(token) {
  let data;
  try {
    data = await api(`/api/public/consent/${encodeURIComponent(token)}`);
  } catch (error) {
    app.innerHTML = `<div class="consent-page"><div class="consent-top"><div class="auth-brand"><div class="brand-mark">IO</div><div><div class="brand-name">InterviewOS</div><div class="brand-sub">Candidate notice</div></div></div></div><div class="consent-fail"><div class="eyebrow">Cannot open</div><h1>链接不可用</h1><p class="muted">${esc(error.message || '链接已过期或不存在。')}</p></div></div>`;
    return;
  }
  const consent = data.consent;
  const granted = consent.some((s) => s.status === 'granted');
  const refused = consent.every((s) => s.status === 'refused');
  const revoked = consent.every((s) => s.status === 'revoked');
  const showForm = !granted;
  const selected = (scope) => {
    const row = consent.find((s) => s.scope === scope);
    return row?.status === 'granted' ? 'checked' : '';
  };
  const statusLine = granted
    ? '你已选择同意以下范围；面试官可以在授权范围内采集、转写与评估。'
    : refused
      ? '你已拒绝采集。面试将使用无 AI 手动记录；不会录音、转写或生成 AI 评分。如改变主意，可在下方重新选择范围并同意；本次拒绝会保留在审计记录中。'
      : revoked
        ? '你已撤回全部同意；已采集的音频、转录与评分卡已删除。如重新参加，可在下方重新授权；此前数据不会恢复。'
        : '请阅读说明后选择是否同意。';
  app.innerHTML = `
    <div class="consent-page">
      <div class="consent-top">
        <div class="auth-brand"><div class="brand-mark">IO</div><div><div class="brand-name">InterviewOS</div><div class="brand-sub">Candidate notice</div></div></div>
        <div>${esc(data.text_version)}</div>
      </div>
      <div class="consent-card">
        <div class="eyebrow">面试智控 · 候选人知情与选择</div>
        <h1>${esc(data.session.job_title)} · 面试告知</h1>
        <div class="session-meta"><span>候选人 <b>${esc(data.session.candidate_name)}</b></span><span>面试官 <b>${esc(data.session.interviewer_name)}</b></span><span>方式 <b>${esc(MODE_LABELS[data.session.mode] || data.session.mode)}</b></span></div>
        <h2>这项面试会如何使用 AI？</h2>
        <p>InterviewOS 是面试官侧的记录与证据整理工具。它只做三件事：在你同意后采集音频、把音频转写为文字、按岗位评分标准生成带证据的评分草稿。最终评分由面试官人工复核。</p>
        <ul>
          <li>不采集视频、不做面部识别、不做情绪/声纹分析。</li>
          <li>不自动录用或淘汰；AI 不输出 hire / no_hire 结论。</li>
          <li>你可以拒绝、部分同意，或在面试后撤回；拒绝不影响面试进行。</li>
        </ul>
        <h2>请选择你同意的范围</h2>
        <div class="consent-status">${esc(statusLine)}</div>
        ${granted ? `<div class="consent-scope-list">${consent.map((s) => `<div class="consent-scope"><div class="body"><div class="label">${esc(SCOPE_LABELS[s.scope] || s.scope)}</div><div class="desc">${esc(SCOPE_STATUS[s.status]?.[0] || s.status)}</div></div></div>`).join('')}</div>` : ''}
        ${showForm ? `<div class="consent-scope-list">
          <label class="consent-scope"><input type="checkbox" data-scope="record" ${selected('record')} /><div class="body"><div class="label">${esc(SCOPE_LABELS.record)}</div><div class="desc">这是转写与 AI 评估的前提。拒绝后进入无 AI 手动流程。</div></div></label>
          <label class="consent-scope"><input type="checkbox" data-scope="transcribe" ${selected('transcribe')} /><div class="body"><div class="label">${esc(SCOPE_LABELS.transcribe)}</div><div class="desc">将音频转成带时间戳的文字，供面试官回看。</div></div></label>
          <label class="consent-scope"><input type="checkbox" data-scope="ai_evaluate" ${selected('ai_evaluate')} /><div class="body"><div class="label">${esc(SCOPE_LABELS.ai_evaluate)}</div><div class="desc">AI 只生成带证据的草稿；最终评分由人确认。</div></div></label>
        </div>
        <div class="consent-actions"><button class="btn primary lg" type="button" id="consent-grant">${refused ? '重新选择并同意' : revoked ? '重新授权' : '同意并继续'}</button>${refused || revoked ? '' : '<button class="btn" type="button" id="consent-refuse">拒绝采集，使用手动流程</button>'}</div>` : `<div class="consent-actions">${granted ? '<button class="btn" type="button" id="consent-withdraw">撤回全部同意</button>' : ''}</div>`}
        <div class="consent-status" style="margin-top:20px"><b>关于数据：</b>音频默认保留 30 天；转录 180 天；评分卡 365 天；同意记录 2 年（具体以客户政策为准）。你有权联系面试官了解或要求删除。若你撤回同意，系统将停止采集，并删除已采集的音频、转录与 AI 评分卡。</div>
      </div>
      <div class="consent-foot">本页面不要求安装 App；面试官不能代替你勾选。若你不方便操作，请直接告知面试官使用手动记录。<br/>InterviewOS AI Hiring OS · 本地演示环境</div>
    </div>`;
  const boxes = [...document.querySelectorAll('[data-scope]')];
  const syncDeps = () => {
    const record = boxes.find((b) => b.dataset.scope === 'record');
    const transcribe = boxes.find((b) => b.dataset.scope === 'transcribe');
    const ai = boxes.find((b) => b.dataset.scope === 'ai_evaluate');
    if (!record || !transcribe || !ai) return;
    if (!record.checked) { transcribe.checked = false; ai.checked = false; }
    transcribe.disabled = !record.checked;
    if (!transcribe.checked) ai.checked = false;
    ai.disabled = !transcribe.checked;
    const grantButton = document.getElementById('consent-grant');
    if (grantButton) grantButton.disabled = !record.checked;
  };
  boxes.forEach((box) => box.addEventListener('change', syncDeps));
  syncDeps();
  const post = async (body) => {
    try {
      const result = await api(`/api/public/consent/${encodeURIComponent(token)}`, { method: 'POST', body: JSON.stringify(body) });
      toast('已记录你的选择', 'success');
      await renderConsent(token);
    } catch (error) { toast(error.message, 'error'); }
  };
  document.getElementById('consent-grant')?.addEventListener('click', () => {
    const scopes = boxes.filter((b) => b.checked).map((b) => b.dataset.scope);
    if (!scopes.length) { toast('请至少选择一项；或者选择“拒绝”', 'error'); return; }
    post({ decision: 'grant', scopes });
  });
  document.getElementById('consent-refuse')?.addEventListener('click', () => {
    if (!window.confirm('拒绝后不会录音、转写或生成 AI 评分卡；面试仍可手动进行。继续？')) return;
    post({ decision: 'refuse', scopes: [] });
  });
  document.getElementById('consent-withdraw')?.addEventListener('click', () => {
    if (!window.confirm('撤回后将停止采集，并删除已采集的音频、转录与 AI 评分卡。继续？')) return;
    post({ decision: 'withdraw', scopes: [] });
  });
  document.getElementById('consent-retry')?.addEventListener('click', () => renderConsent(token));
}

async function render() {
  const token = ++state.renderToken;
  const path = location.pathname;
  if (path.startsWith('/consent/')) {
    const consentToken = decodeURIComponent(path.split('/')[2] || '');
    if (!consentToken) { app.innerHTML = '<div class="consent-fail">链接不完整。</div>'; return; }
    await renderConsent(consentToken);
    return;
  }
  if (!state.booted) {
    state.booted = true;
    try {
      const me = await api('/api/auth/session');
      state.user = me.user;
    } catch {
      state.user = null;
    }
    if (!state.config) {
      try { state.config = await api('/api/config'); } catch { /* public config is optional */ }
    }
  }
  if (token !== state.renderToken) return;
  if (path === '/careers') { await renderCareers(); return; }
  if (path.startsWith('/careers/')) {
    const parts = path.split('/');
    await renderCareerJob(parts[2], parts[4]);
    return;
  }
  if (!state.user) {
    if (path !== '/login') { history.replaceState({}, '', '/login'); }
    await renderLogin();
    return;
  }
  if (path === '/login') { history.replaceState({}, '', '/'); await render(); return; }
  if (state.user.role === 'auditor' && path !== '/audit') { history.replaceState({}, '', '/audit'); await render(); return; }
  if (path === '/identity' && state.user.role !== 'admin') { renderErrorPage('没有权限', '身份与目录仅租户管理员可见。'); return; }
  if (path === '/notifications' && !['admin', 'recruiter'].includes(state.user.role)) { renderErrorPage('没有权限', '通知发件箱仅管理员/招聘官可见。'); return; }
  if (state.user.isPlatformAdmin && !path.startsWith('/platform')) { history.replaceState({}, '', '/platform'); await render(); return; }
  if (path === '/' || path === '') { await renderDashboard(); return; }
  if (path === '/sessions') { await renderSessions(); return; }
  if (path.startsWith('/sessions/')) { await renderSessionDetail(path.split('/')[2]); return; }
  if (path === '/notifications') { await renderNotifications(); return; }
  if (path === '/identity') { await renderOidcScim(); return; }
  if (path === '/rubrics') { await renderRubrics(); return; }
  if (path.startsWith('/rubrics/')) { await renderRubricDetail(path.split('/')[2]); return; }
  if (path === '/ai-desk') { await renderAiDesk(); return; }
  if (path === '/jobs') { await renderJobs(); return; }
  if (path.startsWith('/jobs/')) { await renderJobDetail(path.split('/')[2]); return; }
  if (path === '/hiring-memory') { await renderHiringMemory(); return; }
  if (path === '/usage') { await renderUsage(); return; }
  if (path === '/talent') { await renderTalent(); return; }
  if (path === '/offers') { await renderOffers(); return; }
  if (path.startsWith('/offers/')) { await renderOfferDetail(path.split('/')[2]); return; }
  if (path === '/interview-proposals') { await renderProposals(); return; }
  if (path === '/billing') { await renderBilling(); return; }
  if (path === '/settings') {
    if (state.user.role !== 'admin') { renderErrorPage('没有权限', '企业设置仅租户管理员可见。'); return; }
    await renderSettings(); return;
  }
  if (path.startsWith('/platform') && !state.user.isPlatformAdmin) { renderErrorPage('没有权限', '平台经营页仅平台管理员可见。'); return; }
  if (path === '/platform') { await renderPlatform(); return; }
  if (path.startsWith('/platform/tenants/')) { await renderPlatformTenant(path.split('/')[3]); return; }
  if (path === '/platform/audit') { await renderPlatformAudit(); return; }
  if (path === '/platform/billing') { await renderPlatformBilling(); return; }
  if (path === '/audit') { await renderAudit(); return; }
  renderErrorPage('页面不存在', '请从左侧导航进入。');
}

async function boot() {
  try { state.config = await api('/api/config'); } catch { /* optional */ }
  try {
    const me = await api('/api/auth/session');
    state.user = me.user;
  } catch {
    state.user = null;
  }
  state.booted = true;
  window.addEventListener('popstate', () => render());
  document.addEventListener('click', (event) => {
    const link = event.target.closest('a[data-link]');
    if (link) {
      if (event.metaKey || event.ctrlKey || event.shiftKey) return;
      event.preventDefault();
      navigate(link.getAttribute('href'));
      return;
    }
    const logout = event.target.closest('[data-logout]');
    if (logout) {
      api('/api/auth/logout', { method: 'POST' }).finally(() => {
        state.user = null;
        navigate('/login');
      });
      return;
    }
    const copy = event.target.closest('[data-copy]');
    if (copy) {
      const text = copy.dataset.copy;
      if (navigator.clipboard?.writeText) {
        navigator.clipboard.writeText(text).then(() => toast('候选人链接已复制', 'success')).catch(() => toast('复制失败，请手动选择链接', 'error'));
      } else {
        window.prompt('复制候选人链接：', text);
      }
      return;
    }
  });
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') closeModal();
  });
  await render();
}

boot();

// ===== AI Hiring OS views =====

// It reuses app.js's globals: state, api, shell, toast, esc, badge, fmtDate, closeModal, navigate, openNewSessionModal.
/* global state, api, shell, toast, esc, badge, fmtDate, closeModal, navigate, openNewSessionModal */

const AI_AGENT_LABELS = {
  job_intake: 'Job Intake Agent',
  review_agent: 'Review Agent',
};

const AI_STRENGTH = {
  strong: ['强证据', 'green'],
  evidence: ['有证据', 'teal'],
  partial: ['部分证据', 'gold'],
};

function aiStrengthBadge(strength) {
  const [label, color] = AI_STRENGTH[strength] || ['证据', 'gray'];
  return badge(label, color);
}

function aiQuoteHtml(highlight) {
  return `<div class="evidence"><div class="meta">${esc(highlight.label)} · ${esc(highlight.strength)}</div><div>“${esc(highlight.quote)}”</div></div>`;
}

function aiAgentRunRow(run) {
  const statusLabel = run.status === 'completed' ? ['已完成', 'green'] : run.status === 'approved' ? ['已批准', 'teal'] : run.status === 'rejected' ? ['已拒绝', 'red'] : run.status === 'failed' ? ['失败', 'red'] : [run.status, 'gray'];
  return `<tr>
    <td><span class="cell-main">${esc(AI_AGENT_LABELS[run.agent] || run.agent)}</span><span class="cell-sub">${fmtDate(run.created_at)}</span></td>
    <td>${badge(statusLabel[0], statusLabel[1])}</td>
    <td><span class="cell-main">${esc(run.provider || 'mock')}</span><span class="cell-sub">${esc(run.model || '—')}</span></td>
    <td>${run.prompt_tokens + run.completion_tokens}</td>
    <td>${run.needs_approval ? '需要' : '—'}</td>
    <td>${run.agent === 'job_intake' && run.status === 'completed' ? `<button class="btn sm primary" data-ai-approve="${esc(run.id)}">批准建职位</button>` : ''}</td>
  </tr>`;
}

async function runCandidatesBrief(sessionId) {
  const result = await api(`/api/sessions/${encodeURIComponent(sessionId)}/brief`, { method: 'POST', body: '{}' });
  state.aiBrief = { sessionId, result };
  return result;
}

function aiBriefHtml(session, brief) {
  if (!brief) return '';
  const bundle = brief.bundle || {};
  return `<div class="panel">
    <div class="panel-head"><div><h2>4 · AI Candidate Brief</h2><div class="sub">Review Agent · 只整理证据，不做录用/淘汰；每条引文可回到转录。</div></div>${badge('需要人工复核', 'gold')}</div>
    <div class="banner blue"><span class="ico">i</span><div><b>AI 只整理证据，不做决定。</b> 每条摘要/证据来自转录、简历与 Hiring Memory；由面试官确认。</div></div>
    <div class="panel" style="box-shadow:none;border:0;padding:0;margin:0 0 12px">
      <div class="small muted">AI 摘要</div>
      <div style="margin-top:6px;line-height:1.7">${esc(bundle.summary || '')}</div>
    </div>
    <div class="small muted">证据（只采候选人陈述）</div>
    <div class="evidence-list">${(bundle.highlights || []).map(aiQuoteHtml).join('') || '<div class="small muted">暂无逐字证据。</div>'}</div>
    ${(bundle.gaps || []).length ? `<div class="banner" style="border-color:#f1d7b4;background:var(--gold-soft);color:#7a4a06"><span class="ico">!</span><div><b>证据缺口：</b>${bundle.gaps.map(esc).join('；')}</div></div>` : ''}
    <div class="small muted" style="margin-top:10px">建议追问</div>
    <div class="stack" style="margin-top:6px">${(bundle.followups || []).map((item, index) => `<div class="card" style="padding:10px 12px"><b>${index + 1}. ${esc(item.question)}</b><div class="small muted" style="margin-top:3px">${esc(item.purpose)}</div></div>`).join('')}</div>
    <div class="small muted" style="margin-top:10px">Hiring Brain：${esc(brief.provider)} / ${esc(brief.model)} · run ${esc(brief.run_id)} · 等待人工复核</div>
  </div>`;
}

async function renderAiDesk() {
  let intakeResult;
  let runs;
  const canManage = ['admin', 'recruiter'].includes(state.user.role);
  try {
    const requests = canManage ? [api('/api/agent-runs'), api('/api/usage')] : [];
    const [r, u] = requests.length ? await Promise.all(requests) : [null, null];
    runs = r?.runs || [];
    state.aiUsage = u || null;
  } catch (error) {
    authErrorMessage(error);
    return;
  }
  const usage = state.aiUsage || {};
  const content = `
    <div class="hero">
      <div>
        <div class="eyebrow">AI Hiring Desk</div>
        <h1>一句话，启动一个招聘。</h1>
        <p>AI 招聘团队会理解需求、生成 JD、Rubric、面试计划与渠道文案；所有发布、评分、录用仍由人确认。每个 AI 结论都带证据。</p>
      </div>
      <div class="hero-side">
        ${canManage ? '<button class="btn" id="ai-intake-run">生成招聘方案</button>' : ''}
        <a class="btn ghost" href="/jobs" data-link>查看职位</a>
        ${canManage ? '' : '<a class="btn ghost" href="/sessions" data-link>我的面试</a>'}
      </div>
    </div>
    ${mockBanner()}
    ${canManage ? `<div class="panel">
      <div class="panel-head"><div><h2>Tell the hiring team</h2><div class="sub">Job Intake Agent｜只生成待审批草案，不自动发布。</div></div>${badge('Human approval on', 'teal')}</div>
      <div class="banner blue"><span class="ico">i</span><div>提示：AI 生成的 Rubric 会绑定为新职位草稿的评分标准；发布/渠道仍需你确认。</div></div>
      <textarea id="ai-intake-brief" class="textarea" style="min-height:86px" placeholder="例如：招一个 3 年经验的后端工程师，重点看分布式和 ownership，上海，2 个 HC，Q1 到岗。"></textarea>
      <div class="row" style="margin-top:10px"><button class="btn primary" id="ai-intake-submit">生成招聘方案</button><span class="small muted">AI 会追问缺的信息；不会自动发布/筛选/录用。</span></div>
      <div id="ai-intake-result" style="margin-top:14px"></div>
    </div>` : `<div class="banner"><span class="ico">i</span><div>面试官视角：进入你参与的面试，使用 Candidate Brief 整理证据；Job Intake 由招聘官/管理员执行。</div></div>`}
    <div class="panel">
      <div class="panel-head"><div><h2>Agent runs</h2><div class="sub">每次 Agent 运行都可追溯；批准/拒绝留审计。</div></div>${canManage ? '<a class="btn sm" href="/audit" data-link>查看审计</a>' : ''}</div>
      ${runs.length ? `<div class="table-wrap"><table><thead><tr><th>Agent</th><th>状态</th><th>模型</th><th>tokens</th><th>人审</th><th></th></tr></thead><tbody>${runs.map(aiAgentRunRow).join('')}</tbody></table></div>` : '<div class="empty-state"><div class="big">✦</div><div>还没有 Agent runs。</div></div>'}
    </div>
    <div class="grid-3">
      ${canManage ? `<div class="card" style="padding:16px"><div class="eyebrow">Hiring Brain</div><div class="strong">AI 小时</div><div class="stat-card" style="box-shadow:none;border:0;padding:1px 0"><div class="n" style="font-size:22px">${Number(usage.ai_hours?.used || 0).toFixed(1)} / ${usage.ai_hours?.limit || 0}</div><div class="l">${usage.ai_hours?.percent || 0}% · 本周期</div></div></div>` : ''}
      <div class="card" style="padding:16px"><div class="eyebrow">Trust</div><div class="strong">不做录用决定</div><p class="small muted" style="margin-top:6px">AI 输出证据/缺口/追问；评分与决定由人确认。</p></div>
      <div class="card" style="padding:16px"><div class="eyebrow">Memory</div><div class="strong">租户私有</div><p class="small muted" style="margin-top:6px">Hiring Memory 只在本租户内使用，不跨租户训练。</p></div>
    </div>`;
  app.innerHTML = shell('ai-desk', content);
  const runIntake = async () => {
    const brief = document.getElementById('ai-intake-brief').value.trim();
    if (!brief) { toast('请先描述招聘需求', 'error'); return; }
    const button = document.getElementById('ai-intake-submit');
    button.disabled = true;
    button.textContent = 'AI 正在生成…';
    try {
      intakeResult = await api('/api/agents/job-intake', { method: 'POST', body: JSON.stringify({ brief }) });
      toast('招聘方案已生成，等待你批准', 'success');
      const target = document.getElementById('ai-intake-result');
      target.innerHTML = intakeResult.jobs.map((job) => `<div class="panel" style="box-shadow:none;background:#fbfcfe">
        <div class="panel-head"><div><h2>${esc(job.title || '职位')}</h2><div class="sub">${esc(job.dept || '')} · ${esc(job.location || '')} · ${esc(String(job.headcount || 1))} HC · ${esc(job.salary_min || '')}–${esc(job.salary_max || '')}</div></div>${badge('等待你确认', 'gold')}</div>
        <div class="small muted">JD</div><div style="margin:5px 0 10px">${esc(job.jd || '')}</div>
        <div class="small muted">评分标准</div><div style="margin:5px 0 10px">${esc(job.rubric?.name || '')} · ${esc(String(job.rubric?.competencies?.length || 0))} 个能力项</div>
        <div class="small muted">面试计划</div><div style="margin:5px 0 10px">${(job.interview_plan || []).map((step) => `${esc(step.stage)}（${esc(step.focus)} ${esc(String(step.minutes || ''))}min）`).join(' → ')}</div>
        <div class="actions"><button class="btn primary" data-ai-approve="${esc(intakeResult.run_id)}">批准并创建职位草稿</button></div>
      </div>`).join('');
      bindApproveButtons();
      button.disabled = false;
      button.textContent = '重新生成';
    } catch (error) {
      toast(error.message, 'error');
      button.disabled = false;
      button.textContent = '生成招聘方案';
    }
  };
  if (canManage) {
    document.getElementById('ai-intake-submit')?.addEventListener('click', runIntake);
    document.getElementById('ai-intake-run')?.addEventListener('click', () => document.getElementById('ai-intake-submit')?.click());
    bindApproveButtons();
  }
}

function bindApproveButtons() {
  document.querySelectorAll('[data-ai-approve]').forEach((button) => {
    button.addEventListener('click', async () => {
      button.disabled = true;
      try {
        await api(`/api/agent-runs/${encodeURIComponent(button.dataset.aiApprove)}/approve`, { method: 'POST', body: '{}' });
        toast('已创建职位草稿；请到职位页审批/发布', 'success');
        navigate('/jobs');
      } catch (error) {
        toast(error.message, 'error');
        button.disabled = false;
      }
    });
  });
}

async function renderJobs() {
  // Job list + channels; channel connections are explicit, never faked.
  let jobs;
  let overview;
  try {
    const [j, o] = await Promise.all([api('/api/jobs'), api('/api/hiring/overview')]);
    jobs = j.jobs;
    overview = o;
  } catch (error) {
    authErrorMessage(error);
    return;
  }
  const canManage = ['admin', 'recruiter'].includes(state.user.role);
  const content = `
    <div class="page-head"><div><div class="eyebrow">Jobs & Channels</div><h1>职位与发布</h1><div class="sub">创建/审批/发布职位，统一收集申请。当前版本渠道连接需客户企业账号；不自建流量。</div></div>${canManage ? '<div class="actions"><button class="btn primary" id="job-new">＋ 新建职位</button></div>' : ''}</div>
    ${mockBanner()}
    <div class="stat-grid">
      <div class="stat-card"><div class="n">${overview.active_jobs}</div><div class="l">在招职位</div><div class="h">共 ${overview.jobs} 个</div></div>
      <div class="stat-card"><div class="n">${overview.applications}</div><div class="l">候选人申请</div><div class="h">按阶段查看</div></div>
      <div class="stat-card"><div class="n">${overview.channels.filter((c) => c.status === 'connected').length}</div><div class="l">已连接渠道</div><div class="h">官网/微信可用</div></div>
      <div class="stat-card"><div class="n">${Object.values(overview.pipeline.reduce((acc, row) => { acc[row.stage] = row.count; return acc; }, {})).reduce((a, b) => a + b, 0)}</div><div class="l">流程中</div><div class="h">申请/初筛/面试/Offer</div></div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>职位列表</h2><div class="sub">职位审批后才能发布；未连接渠道不会伪造发布。</div></div></div>
      ${jobs.length ? `<div class="table-wrap"><table><thead><tr><th>职位</th><th>部门/地点</th><th>状态</th><th>审批</th><th>渠道</th><th>申请</th><th></th></tr></thead><tbody>${jobs.map((job) => `<tr>
        <td><a href="/jobs/${esc(job.id)}" data-link><span class="cell-main">${esc(job.title)}</span><span class="cell-sub">${esc(String(job.headcount))} 个 HC</span></a></td>
        <td>${esc(job.dept || '—')}<div class="small muted">${esc(job.location || '')}</div></td>
        <td>${badge(job.status_label, job.status === 'recruiting' ? 'green' : job.status === 'draft' ? 'gray' : 'gold')}</td>
        <td>${badge(job.approval_status === 'approved' ? '已批准' : job.approval_status === 'rejected' ? '已拒绝' : '待审批', job.approval_status === 'approved' ? 'green' : 'gold')}</td>
        <td>${job.published_channels} 个已发布</td>
        <td>${job.applications}</td>
        <td><a class="btn sm" href="/jobs/${esc(job.id)}" data-link>查看</a></td>
      </tr>`).join('')}</tbody></table></div>` : '<div class="empty-state"><div class="big">▤</div><div>还没有职位。</div></div>'}
    </div>
    <div class="panel"><div class="panel-head"><div><h2>渠道</h2><div class="sub">官网/微信可直接连接；招聘平台需要客户账号与官方 API/合作。</div></div></div>
      <div class="table-wrap"><table><thead><tr><th>渠道</th><th>状态</th><th>最后同步</th><th></th></tr></thead><tbody>${overview.channels.map((channel) => `<tr><td>${esc(channel.name)}</td><td>${badge(channel.status === 'connected' ? '已连接' : channel.status === 'available' ? '可用' : '未连接', channel.status === 'connected' || channel.status === 'available' ? 'green' : 'gray')}</td><td>${channel.last_sync_at ? fmtDate(channel.last_sync_at) : '—'}</td><td>${canManage && channel.status !== 'connected' && ['career_site', 'wechat'].includes(channel.provider) ? `<button class="btn sm" data-ai-connect-channel="${esc(channel.id)}">连接</button>` : ''}</td></tr>`).join('')}</tbody></table></div>
    </div>`;
  app.innerHTML = shell('jobs', content);
  document.getElementById('job-new')?.addEventListener('click', openNewJobModal);
  document.querySelectorAll('[data-ai-connect-channel]').forEach((button) => {
    button.addEventListener('click', async () => {
      try {
        await api(`/api/channels/${encodeURIComponent(button.dataset.aiConnectChannel)}/connect`, { method: 'POST', body: '{}' });
        toast('渠道已连接', 'success');
        render();
      } catch (error) { toast(error.message, 'error'); }
    });
  });
}

function openNewJobModal() {
  modalRoot.innerHTML = `
    <div class="modal-backdrop" id="job-modal">
      <div class="modal" role="dialog" aria-modal="true">
        <div class="modal-head"><div><h2>新建职位</h2><div class="sub">创建后进入待审批；审批通过后才能发布。</div></div><button class="modal-close" type="button" data-close-modal aria-label="关闭">×</button></div>
        <div class="modal-body"><form id="job-form" class="form-grid">
          <div class="field full"><label for="jf-title">职位名称</label><input class="input" id="jf-title" required /></div>
          <div class="field"><label for="jf-dept">部门</label><input class="input" id="jf-dept" /></div>
          <div class="field"><label for="jf-location">地点</label><input class="input" id="jf-location" /></div>
          <div class="field"><label for="jf-hc">HC</label><input class="input" id="jf-hc" type="number" value="1" min="1" /></div>
          <div class="field"><label for="jf-salary">薪酬范围（月）</label><div class="row"><input class="input" id="jf-salary-min" type="number" placeholder="最低" /><input class="input" id="jf-salary-max" type="number" placeholder="最高" /></div></div>
          <div class="field full"><label for="jf-jd">JD</label><textarea class="textarea" id="jf-jd"></textarea></div>
          <div class="form-actions full"><button class="btn" type="button" data-close-modal>取消</button><button class="btn primary" type="submit">创建职位</button></div>
        </form></div>
      </div>
    </div>`;
  modalRoot.querySelectorAll('[data-close-modal]').forEach((btn) => btn.addEventListener('click', closeModal));
  document.getElementById('job-modal').addEventListener('click', (e) => { if (e.target.id === 'job-modal') closeModal(); });
  document.getElementById('job-form').addEventListener('submit', async (event) => {
    event.preventDefault();
    try {
      const job = await api('/api/jobs', { method: 'POST', body: JSON.stringify({
        title: document.getElementById('jf-title').value.trim(),
        dept: document.getElementById('jf-dept').value.trim(),
        location: document.getElementById('jf-location').value.trim(),
        headcount: Number(document.getElementById('jf-hc').value || 1),
        salary_min: document.getElementById('jf-salary-min').value || null,
        salary_max: document.getElementById('jf-salary-max').value || null,
        jd: document.getElementById('jf-jd').value.trim(),
      }) });
      closeModal();
      toast('职位已创建，等待审批', 'success');
      navigate(`/jobs/${job.id}`);
    } catch (error) { toast(error.message, 'error'); }
  });
}

async function renderJobDetail(jobId) {
  let job;
  let channels;
  try {
    const [j, c] = await Promise.all([api(`/api/jobs/${encodeURIComponent(jobId)}`), api('/api/channels')]);
    job = j;
    channels = c.channels;
  } catch (error) {
    if (error.status === 401) { authErrorMessage(error); return; }
    renderErrorPage('无法打开职位', error.message);
    return;
  }
  const canManage = ['admin', 'recruiter'].includes(state.user.role);
  const stageOptions = [['new', '新申请'], ['screening', '初筛'], ['interview', '面试中'], ['offer', 'Offer'], ['hired', '已入职'], ['rejected', '已淘汰']];
  // Application rows also expose Offer and interview-invite creation.
  const content = `
    <a class="back-link" href="/jobs" data-link>← 职位与发布</a>
    <div class="page-head"><div><div class="eyebrow">Job · ${esc(job.id)}</div><h1>${esc(job.title)}</h1><div class="sub">${esc(job.dept || '')} · ${esc(job.location || '')} · ${esc(String(job.headcount))} 个 HC · ${esc(job.recruiter_name || '')}</div></div>${canManage ? `<div class="actions">${job.approval_status !== 'approved' ? `<button class="btn" id="job-approve">审批通过</button>` : ''}${job.status !== 'recruiting' ? `<button class="btn primary" id="job-open">开始招聘</button>` : ''}</div>` : ''}</div>
    ${mockBanner()}
    <div class="chips">${badge(job.status_label, job.status === 'recruiting' ? 'green' : 'gray')} ${badge(job.approval_status === 'approved' ? '已审批' : '待审批', job.approval_status === 'approved' ? 'green' : 'gold')}</div>
    <div class="stack">
      <div class="panel"><div class="panel-head"><div><h2>候选人流程</h2><div class="sub">申请/初筛/面试/Offer/已入职；AI 证据挂在面试会话。</div></div></div>
        ${job.pipeline.length ? `<div class="table-wrap"><table><thead><tr><th>候选人</th><th>来源</th><th>阶段</th><th></th></tr></thead><tbody>${job.pipeline.map((application) => `<tr><td><span class="cell-main">${esc(application.candidate_name)}</span><span class="cell-sub">${esc(application.candidate_email || '')}</span></td><td>${esc(application.source || '')}</td><td>${canManage ? `<select class="select" data-ai-stage="${esc(application.id)}" style="min-width:100px">${stageOptions.map(([value, label]) => `<option value="${value}" ${application.stage === value ? 'selected' : ''}>${label}</option>`).join('')}</select>` : badge(application.stage_label, 'blue')}</td><td><div class="row">${canManage ? `<button class="btn sm" data-ai-screen="${esc(application.id)}">AI 筛选</button><button class="btn sm" data-invite-app="${esc(application.id)}">面试邀请</button><button class="btn sm" data-offer-app="${esc(application.id)}">建 Offer</button>` : ''}</div></td></tr>`).join('')}</tbody></table></div>` : '<div class="empty-state"><div class="big">◉</div><div>还没有候选人申请。</div></div>'}
        <div id="screening-result"></div>
      </div>
      <div class="panel"><div class="panel-head"><div><h2>职位信息</h2>${canManage ? '<div class="sub">可用 Sourcing Agent 从本租户人才库检索，不抓取外部来源；触达需人工批准。</div>' : ''}</div></div>
        ${canManage ? '<div class="actions" style="margin-bottom:10px"><button class="btn" id="ai-source-btn">AI 寻源（人才库）</button></div><div id="sourcing-result"></div>' : ''}
        <div class="small muted">JD</div><p style="margin:5px 0 10px">${esc(job.jd || '—')}</p>
        <div class="small muted">要求</div>${job.requirements.length ? `<ul>${job.requirements.map((req) => `<li>${esc(req)}</li>`).join('')}</ul>` : '<p class="small muted">未填写</p>'}
        <div class="small muted">评分标准</div><p>${esc(job.rubric_name || '未绑定')}</p>
      </div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>发布渠道</h2><div class="sub">审批通过后才可发布；招聘平台需客户账号与官方 API/合作。</div></div></div>
      <div class="table-wrap"><table><thead><tr><th>渠道</th><th>状态</th><th></th></tr></thead><tbody>${channels.map((channel) => {
        const posting = job.postings.find((p) => p.channel_id === channel.id);
        return `<tr><td>${esc(channel.name)}</td><td>${badge(posting?.status === 'published' ? '已发布' : '未发布', posting?.status === 'published' ? 'green' : 'gray')}</td><td>${canManage && job.approval_status === 'approved' && posting?.status !== 'published' ? `<button class="btn sm" data-ai-publish="${esc(channel.id)}">发布</button>` : ''}</td></tr>`;
      }).join('')}</tbody></table></div>
    </div>`;
  app.innerHTML = shell('jobs', content);
  document.getElementById('job-approve')?.addEventListener('click', async () => {
    try { await api(`/api/jobs/${encodeURIComponent(job.id)}`, { method: 'PATCH', body: JSON.stringify({ approval_status: 'approved' }) }); toast('职位已审批', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  });
  document.getElementById('job-open')?.addEventListener('click', async () => {
    try { await api(`/api/jobs/${encodeURIComponent(job.id)}`, { method: 'PATCH', body: JSON.stringify({ status: 'recruiting' }) }); toast('职位已开始招聘', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  });
  document.querySelectorAll('[data-ai-stage]').forEach((select) => {
    select.addEventListener('change', async () => {
      try { await api(`/api/applications/${encodeURIComponent(select.dataset.aiStage)}`, { method: 'PATCH', body: JSON.stringify({ stage: select.value }) }); toast('阶段已更新', 'success'); } catch (error) { toast(error.message, 'error'); }
    });
  });
  document.querySelectorAll('[data-ai-screen]').forEach((button) => {
    button.addEventListener('click', async () => {
      button.disabled = true;
      button.textContent = 'Cue 正在整理…';
      try {
        const result = await api(`/api/applications/${encodeURIComponent(button.dataset.aiScreen)}/screen`, { method: 'POST', body: '{}' });
        const panel = document.getElementById('screening-result');
        const screening = result.screening || {};
        panel.innerHTML = `<div class="panel" style="box-shadow:none;background:#fbfcfe"><div class="panel-head"><div><h2>Screening Agent</h2><div class="sub">${esc(result.provider)} / ${esc(result.model)} · run ${esc(result.run_id)} · 不自动通过/淘汰</div></div>${badge('待人工判断', 'gold')}</div><p>${esc(screening.summary || '')}</p><div class="small muted">匹配证据</div><ul>${(screening.matches || []).map((item) => `<li><b>${esc(item.label)}</b>：${esc(item.evidence)}</li>`).join('')}</ul>${(screening.gaps || []).length ? `<div class="banner"><span class="ico">!</span><div><b>缺口：</b>${screening.gaps.map(esc).join('；')}</div></div>` : ''}<details><summary class="small">下一步建议问题</summary><p class="small">${esc(screening.next_question || '')}</p></details></div>`;
        panel.scrollIntoView({ block: 'nearest' });
        toast('Screening Agent 已生成匹配与缺口，请人工判断', 'success');
        button.disabled = false;
        button.textContent = '重新筛选';
      } catch (error) { toast(error.message, 'error'); button.disabled = false; button.textContent = 'AI 筛选'; }
    });
  });
  document.querySelectorAll('[data-invite-app]').forEach((button) => button.addEventListener('click', async () => {
    button.disabled = true;
    try {
      const result = await api(`/api/applications/${encodeURIComponent(button.dataset.inviteApp)}/interview-invite`, { method: 'POST', body: '{}' });
      toast(`面试邀请已生成，同意链接已写入通知发件箱（${result.notification.id}）`, 'success');
      navigate('/notifications');
    } catch (error) { toast(error.message, 'error'); button.disabled = false; }
  }));
  document.querySelectorAll('[data-offer-app]').forEach((button) => button.addEventListener('click', async () => {
    button.disabled = true;
    modalRoot.innerHTML = `<div class="modal-backdrop" id="offer-modal"><div class="modal"><div class="modal-head"><div><h2>创建 Offer</h2><div class="sub">创建后进入草案；需提交审批/批准后才能发送。</div></div><button class="modal-close" data-close-modal>×</button></div><div class="modal-body"><form id="offer-form" class="form-grid"><div class="field"><label>月度基本薪酬</label><input class="input" id="off-base" type="number" /></div><div class="field"><label>奖金（月）</label><input class="input" id="off-bonus" type="number" /></div><div class="field"><label>股权</label><input class="input" id="off-equity" /></div><div class="field"><label>入职日期</label><input class="input" id="off-start" type="date" /></div><div class="form-actions full"><button type="button" class="btn" data-close-modal>取消</button><button class="btn primary" type="submit">保存 Offer 草稿</button></div></form></div></div></div>`;
    modalRoot.querySelectorAll('[data-close-modal]').forEach((b) => b.addEventListener('click', closeModal));
    document.getElementById('offer-form').addEventListener('submit', async (event) => {
      event.preventDefault();
      try {
        const offer = await api('/api/offers', { method: 'POST', body: JSON.stringify({ application_id: button.dataset.offerApp, base_salary: document.getElementById('off-base').value || null, bonus: document.getElementById('off-bonus').value || null, equity: document.getElementById('off-equity').value, start_date: document.getElementById('off-start').value || null }) });
        closeModal();
        toast('Offer 草稿已创建', 'success');
        navigate(`/offers/${offer.id}`);
      } catch (error) { toast(error.message, 'error'); button.disabled = false; }
    });
  }));
  document.getElementById('ai-source-btn')?.addEventListener('click', async (event) => {
    const button = event.currentTarget;
    button.disabled = true;
    button.textContent = 'Sourcing Agent 正在检索人才库…';
    try {
      const result = await api(`/api/jobs/${encodeURIComponent(job.id)}/source`, { method: 'POST', body: '{}' });
      const target = document.getElementById('sourcing-result');
      target.innerHTML = `<div class="panel" style="box-shadow:none;background:#fbfcfe"><div class="panel-head"><div><h2>Sourcing Agent</h2><div class="sub">${esc(result.provider)} / ${esc(result.model)} · 仅本租户人才库 · 触碰需人工审批</div></div>${badge('待人工审批', 'gold')}</div><p>${esc(result.summary || '')}</p>${(result.candidates || []).length ? `<div class="table-wrap"><table><thead><tr><th>候选人</th><th>匹配理由</th><th>证据</th><th>缺口</th></tr></thead><tbody>${result.candidates.map((candidate) => `<tr><td>${esc(candidate.name)}</td><td>${esc(candidate.why)}</td><td>${(candidate.evidence || []).map(esc).join('；')}</td><td>${(candidate.gaps || []).map(esc).join('；')}</td></tr>`).join('')}</tbody></table></div>` : '<div class="banner"><span class="ico">!</span><div>人才库没有足够匹配；请先添加人才或降低岗位要求。Sourcing Agent 不会抓取外部网站。</div></div>'}</div>`;
      toast('Sourcing Agent 已给出人才库匹配，请人工判断', 'success');
      button.disabled = false;
      button.textContent = '重新寻源';
    } catch (error) {
      toast(error.message, 'error');
      button.disabled = false;
      button.textContent = 'AI 寻源（人才库）';
    }
  });
  document.querySelectorAll('[data-ai-publish]').forEach((button) => {
    button.addEventListener('click', async () => {
      try { await api(`/api/jobs/${encodeURIComponent(job.id)}/publish`, { method: 'POST', body: JSON.stringify({ channel_id: button.dataset.aiPublish }) }); toast('职位已发布', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
    });
  });
}

async function renderHiringMemory() {
  let memory;
  try { memory = (await api('/api/hiring-memory')).memory; } catch (error) { authErrorMessage(error); return; }
  const canManage = ['admin', 'recruiter'].includes(state.user.role);
  const content = `
    <div class="page-head"><div><div class="eyebrow">Hiring Brain</div><h1>Hiring Memory</h1><div class="sub">公司自己的 Rubric、面试标准、决策记忆；租户私有，不跨租户训练。</div></div>${canManage ? '<div class="actions"><button class="btn primary" id="memory-new">＋ 添加记忆</button></div>' : ''}</div>
    <div class="panel">${memory.map((item) => `<div class="card" style="padding:14px;margin-bottom:10px"><div class="row" style="justify-content:space-between"><b>${esc(item.title)}</b>${badge(item.kind, 'navy')}</div><p class="small muted" style="margin-top:6px">${esc(item.content)}</p></div>`).join('') || '<div class="empty-state">暂无 Hiring Memory。</div>'}</div>`;
  app.innerHTML = shell('memory', content);
  document.getElementById('memory-new')?.addEventListener('click', () => {
    modalRoot.innerHTML = `<div class="modal-backdrop" id="memory-modal"><div class="modal"><div class="modal-head"><div><h2>添加 Hiring Memory</h2><div class="sub">会被 AI Agent 在本租户内使用。</div></div><button class="modal-close" data-close-modal>×</button></div><div class="modal-body"><form id="memory-form" class="form-grid"><div class="field full"><label>标题</label><input class="input" id="mem-title" required /></div><div class="field full"><label>内容</label><textarea class="textarea" id="mem-content" required></textarea></div><div class="form-actions full"><button type="button" class="btn" data-close-modal>取消</button><button class="btn primary" type="submit">保存</button></div></form></div></div></div>`;
    modalRoot.querySelectorAll('[data-close-modal]').forEach((b) => b.addEventListener('click', closeModal));
    document.getElementById('memory-form').addEventListener('submit', async (event) => {
      event.preventDefault();
      try { await api('/api/hiring-memory', { method: 'POST', body: JSON.stringify({ title: document.getElementById('mem-title').value, content: document.getElementById('mem-content').value, kind: 'note' }) }); closeModal(); toast('已添加', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
    });
  });
}

async function renderUsage() {
  let usage;
  try { usage = await api('/api/usage'); } catch (error) {
    if (error.status === 401) { authErrorMessage(error); return; }
    renderErrorPage('无法查看用量', error.message); return;
  }
  const plan = usage.plan || {};
  const content = `
    <div class="page-head"><div><div class="eyebrow">Tenant Usage</div><h1>用量与账单</h1><div class="sub">本租户的席位、AI 小时、套餐与预计账单；改套餐由平台管理员负责。</div></div></div>
    <div class="stat-grid">
      <div class="stat-card"><div class="n">${usage.seats.used} / ${usage.seats.limit ?? '—'}</div><div class="l">面试官席位</div><div class="h">活跃招聘/面试用户</div></div>
      <div class="stat-card"><div class="n">${Number(usage.ai_hours.used || 0).toFixed(1)} / ${usage.ai_hours.limit || 0}</div><div class="l">AI 小时</div><div class="h">${usage.ai_hours.percent || 0}% · ${usage.ai_hours.near_limit ? '接近额度' : '正常'}</div></div>
      <div class="stat-card"><div class="n">${usage.jobs.active} / ${usage.jobs.limit ?? '不限'}</div><div class="l">在招职位</div><div class="h">已发布渠道 ${usage.channels.limit ?? '—'} 个可用</div></div>
      <div class="stat-card"><div class="n">¥${Number(usage.projected_invoice_cny || 0).toLocaleString()}</div><div class="l">套餐年费</div><div class="h">${esc(plan.name || '—')}</div></div>
    </div>
    <div class="grid-2">
      <div class="panel"><div class="panel-head"><div><h2>当前套餐</h2><div class="sub">${esc(plan.period_start || '')} 至 ${esc(plan.period_end || '')}</div></div>${badge(plan.status || '—', 'teal')}</div><div class="stack">${(plan.features || []).map((f) => `<div class="small">✓ ${esc(f)}</div>`).join('')}</div></div>
      <div class="panel"><div class="panel-head"><div><h2>AI 小时趋势</h2><div class="sub">最近 14 天</div></div></div><div class="stack">${(usage.usage || []).map((row) => `<div class="row" style="justify-content:space-between"><span class="small">${esc(row.day)}</span><span class="small">${Number(row.ai_hours).toFixed(1)} h</span></div>`).join('') || '<div class="small muted">暂无用量。</div>'}</div></div>
    </div>`;
  app.innerHTML = shell('usage', content);
}

async function renderPlatform() {
  let data;
  let pending;
  try { data = await api('/api/platform/overview'); } catch (error) {
    if (error.status === 401) { authErrorMessage(error); return; }
    renderErrorPage('无法查看平台经营', error.message); return;
  }
  const content = `
    <div class="page-head"><div><div class="eyebrow">Platform Console</div><h1>经营概览</h1><div class="sub">平台管理员只看租户经营与用量，不读候选人内容。</div></div></div>
    <div class="stat-grid">
      <div class="stat-card"><div class="n">${data.tenants.total}</div><div class="l">租户</div><div class="h">活跃 ${data.tenants.active} · 试用 ${data.tenants.trial}</div></div>
      <div class="stat-card"><div class="n">${data.ai_hours_used.toFixed(1)}</div><div class="l">AI 小时已用</div><div class="h">总额度 ${data.ai_hours_quota}</div></div>
      <div class="stat-card"><div class="n">${data.near_quota.length}</div><div class="l">接近额度</div><div class="h">≥80%</div></div>
      <div class="stat-card"><div class="n">¥${Number(data.arr_proxy_cny).toLocaleString()}</div><div class="l">ARR 近似</div><div class="h">按套餐年费</div></div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>租户用量</h2><div class="sub">按租户查看套餐、席位、AI 小时与预计账单。</div></div></div>
      <div class="table-wrap"><table><thead><tr><th>租户</th><th>套餐</th><th>席位</th><th>AI 小时</th><th>预计年费</th><th></th></tr></thead><tbody>${data.rows.map((row) => `<tr><td>${esc(row.name)}<div class="small muted">${esc(row.id)}</div></td><td>${esc(row.plan?.name || '未订阅')}</td><td>${row.seats.used} / ${row.seats.limit ?? '—'}</td><td>${Number(row.ai_hours.used || 0).toFixed(1)} / ${row.ai_hours.limit || 0} <span class="small muted">(${row.ai_hours.percent}%)</span></td><td>¥${Number(row.projected_invoice_cny || 0).toLocaleString()}</td><td><a class="btn sm" href="/platform/tenants/${esc(row.id)}" data-link>查看</a></td></tr>`).join('')}</tbody></table></div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>治理</h2><div class="sub">支持访问审批/撤销、全局审计；与经营分组。</div></div><a class="btn sm" href="/platform/audit" data-link>平台审计</a></div></div>`;
  app.innerHTML = shell('platform', content);
}

async function renderPlatformTenant(tenantId) {
  let detail;
  let plans;
  try {
    const [d, p] = await Promise.all([api(`/api/platform/tenants/${encodeURIComponent(tenantId)}`), api('/api/platform/plans')]);
    detail = d; plans = p.plans;
  } catch (error) {
    if (error.status === 401) { authErrorMessage(error); return; }
    renderErrorPage('无法打开发租户', error.message); return;
  }
  const usage = detail.usage;
  const content = `
    <a class="back-link" href="/platform" data-link>← 平台经营</a>
    <div class="page-head"><div><div class="eyebrow">Tenant Operations</div><h1>${esc(detail.tenant.name)}</h1><div class="sub">${esc(detail.tenant.id)} · 只显示经营数据与计数，不显示候选人内容。</div></div></div>
    <div class="stat-grid">
      <div class="stat-card"><div class="n">${usage.seats.used} / ${usage.seats.limit ?? '—'}</div><div class="l">活跃席位</div></div>
      <div class="stat-card"><div class="n">${Number(usage.ai_hours.used || 0).toFixed(1)} / ${usage.ai_hours.limit || 0}</div><div class="l">AI 小时</div><div class="h">${usage.ai_hours.percent}%</div></div>
      <div class="stat-card"><div class="n">${detail.counts.jobs}</div><div class="l">职位</div></div>
      <div class="stat-card"><div class="n">${detail.counts.applications}</div><div class="l">申请</div></div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>套餐与订阅</h2><div class="sub">修改套餐/席位/AI 小时会留平台审计。</div></div></div>
      <form id="platform-sub" class="form-grid">
        <div class="field"><label>套餐</label><select class="select" id="ps-plan">${plans.map((plan) => `<option value="${esc(plan.id)}" ${usage.plan?.id === plan.id ? 'selected' : ''}>${esc(plan.name)} · ¥${plan.price_cny.toLocaleString()}</option>`).join('')}</select></div>
        <div class="field"><label>席位</label><input class="input" id="ps-seats" type="number" value="${usage.seats.limit ?? ''}" /></div>
        <div class="field"><label>AI 小时/年</label><input class="input" id="ps-hours" type="number" value="${usage.ai_hours.limit ?? ''}" /></div>
        <div class="field"><label>状态</label><select class="select" id="ps-status">${['active', 'trial', 'paused'].map((s) => `<option value="${s}" ${usage.plan?.status === s ? 'selected' : ''}>${s}</option>`).join('')}</select></div>
        <div class="form-actions full"><button class="btn primary" type="submit">保存订阅</button></div>
      </form>
    </div>`;
  app.innerHTML = shell('platform', content);
  document.getElementById('platform-sub').addEventListener('submit', async (event) => {
    event.preventDefault();
    try {
      const body = { plan_id: document.getElementById('ps-plan').value, seats: Number(document.getElementById('ps-seats').value), ai_hours: Number(document.getElementById('ps-hours').value), status: document.getElementById('ps-status').value };
      await api(`/api/platform/tenants/${encodeURIComponent(tenantId)}`, { method: 'PATCH', body: JSON.stringify(body) });
      toast('订阅已更新', 'success');
      render();
    } catch (error) { toast(error.message, 'error'); }
  });
}

async function renderPlatformAudit() {
  let logs;
  try { logs = (await api('/api/platform/audit?limit=200')).logs; } catch (error) { authErrorMessage(error); return; }
  const content = `<div class="page-head"><div><div class="eyebrow">Platform Audit</div><h1>平台审计</h1><div class="sub">平台操作、订阅修改、Agent 运行与支持访问；只追加。</div></div></div><div class="panel"><div class="audit-list">${logs.length ? logs.map(auditRow).join('') : '<div class="empty-state">暂无平台审计。</div>'}</div></div>`;
  app.innerHTML = shell('platform', content);
}

async function renderPlatformBilling() {
  let invoices;
  let overview;
  try {
    [invoices, overview] = await Promise.all([
      api('/api/platform/invoices').then((r) => r.invoices),
      api('/api/platform/overview'),
    ]);
  } catch (error) { authErrorMessage(error); return; }
  const content = `
    <div class="page-head"><div><div class="eyebrow">Platform Billing</div><h1>账单与收款</h1><div class="sub">发票由平台管理员生成；标记收款会留审计。租户只读自己的账单。</div></div></div>
    <div class="stat-grid">
      <div class="stat-card"><div class="n">¥${Number(overview.revenue?.invoiced_cny || 0).toLocaleString()}</div><div class="l">已开票</div></div>
      <div class="stat-card"><div class="n">¥${Number(overview.revenue?.paid_cny || 0).toLocaleString()}</div><div class="l">已收款</div></div>
      <div class="stat-card"><div class="n">¥${Number(overview.revenue?.open_cny || 0).toLocaleString()}</div><div class="l">未收款</div></div>
      <div class="stat-card"><div class="n">${overview.revenue?.invoice_count || 0}</div><div class="l">发票数</div></div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>租户账单</h2><div class="sub">生成当前周期发票，再标记收款。</div></div></div>
      <div class="table-wrap"><table><thead><tr><th>租户</th><th>当前周期</th><th>发票</th><th></th></tr></thead><tbody>${overview.rows.map((row) => {
        const tenantInvoice = invoices.find((invoice) => invoice.tenant_id === row.id && invoice.status === 'open');
        return `<tr><td>${esc(row.name)}</td><td>¥${Number(row.projected_invoice_cny || 0).toLocaleString()} / 年</td><td>${tenantInvoice ? `¥${Number(tenantInvoice.total_cny).toLocaleString()}（${tenantInvoice.status}）` : '未生成'}</td><td>${tenantInvoice ? `<button class="btn sm" data-pay-invoice="${esc(tenantInvoice.id)}">标记收款</button>` : `<button class="btn sm primary" data-create-invoice="${esc(row.id)}">生成发票</button>`}</td></tr>`;
      }).join('')}</tbody></table></div>
    </div>`;
  app.innerHTML = shell('platform-billing', content);
  document.querySelectorAll('[data-create-invoice]').forEach((button) => button.addEventListener('click', async () => {
    try { await api(`/api/platform/tenants/${encodeURIComponent(button.dataset.createInvoice)}/invoice`, { method: 'POST', body: '{}' }); toast('发票已生成', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  }));
  document.querySelectorAll('[data-pay-invoice]').forEach((button) => button.addEventListener('click', async () => {
    try { await api(`/api/platform/invoices/${encodeURIComponent(button.dataset.payInvoice)}/pay`, { method: 'POST', body: JSON.stringify({ payment_ref: `MANUAL-${Date.now()}` }) }); toast('已标记收款', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  }));
}


// ===== AI Hiring OS v3.0 extended views =====
// AI Hiring OS v3.0 extended views: sourcing, offers, scheduling, billing, settings, identity, platform revenue.

function v3CanManage() { return ['admin', 'recruiter'].includes(state.user.role); }
function v3IsAdmin() { return state.user.role === 'admin'; }

async function renderTalent() {
  let rows;
  try { rows = (await api('/api/talent')).talent; } catch (error) { authErrorMessage(error); return; }
  const content = `
    <div class="page-head"><div><div class="eyebrow">Sourcing</div><h1>人才库</h1><div class="sub">仅本租户授权人才库；Sourcing Agent 只从这里检索，不抓取外部来源。</div></div>${v3CanManage() ? '<div class="actions"><button class="btn primary" id="talent-new">＋ 添加人才</button></div>' : ''}</div>
    <div class="panel">${rows.length ? `<div class="table-wrap"><table><thead><tr><th>候选人</th><th>方向</th><th>技能</th><th>来源</th><th></th></tr></thead><tbody>${rows.map((row) => `<tr><td><span class="cell-main">${esc(row.name)}</span><span class="cell-sub">${esc(row.email || '')}</span></td><td>${esc(row.headline || '—')}</td><td>${(row.skills || []).map(esc).join('、') || '—'}</td><td>${esc(row.source || '')}</td><td><a class="btn sm" href="/jobs" data-link>去职位寻源</a></td></tr>`).join('')}</tbody></table></div>` : '<div class="empty-state"><div class="big">◌</div><div>人才库为空。</div></div>'}</div>`;
  app.innerHTML = shell('talent', content);
  document.getElementById('talent-new')?.addEventListener('click', () => {
    modalRoot.innerHTML = `<div class="modal-backdrop" id="talent-modal"><div class="modal"><div class="modal-head"><div><h2>添加人才</h2><div class="sub">只进入本租户人才库。</div></div><button class="modal-close" data-close-modal>×</button></div><div class="modal-body"><form id="talent-form" class="form-grid"><div class="field"><label>姓名</label><input class="input" id="tf-name" required /></div><div class="field"><label>邮箱</label><input class="input" id="tf-email" type="email" /></div><div class="field full"><label>方向/摘要</label><input class="input" id="tf-headline" /></div><div class="field full"><label>技能（逗号分隔）</label><input class="input" id="tf-skills" /></div><div class="form-actions full"><button type="button" class="btn" data-close-modal>取消</button><button class="btn primary" type="submit">保存</button></div></form></div></div></div>`;
    modalRoot.querySelectorAll('[data-close-modal]').forEach((b) => b.addEventListener('click', closeModal));
    document.getElementById('talent-form').addEventListener('submit', async (event) => {
      event.preventDefault();
      try {
        await api('/api/talent', { method: 'POST', body: JSON.stringify({ name: document.getElementById('tf-name').value, email: document.getElementById('tf-email').value, headline: document.getElementById('tf-headline').value, skills: document.getElementById('tf-skills').value.split(/[,，]/).filter(Boolean) }) });
        closeModal(); toast('已加入人才库', 'success'); render();
      } catch (error) { toast(error.message, 'error'); }
    });
  });
}

async function renderOffers() {
  let offers;
  try { offers = (await api('/api/offers')).offers; } catch (error) { authErrorMessage(error); return; }
  const content = `
    <div class="page-head"><div><div class="eyebrow">Offers</div><h1>Offer</h1><div class="sub">草案 → 审批 → 发送 → 接受/拒绝；接受才进入已入职，拒绝进入已淘汰。</div></div></div>
    <div class="panel">${offers.length ? `<div class="table-wrap"><table><thead><tr><th>候选人</th><th>职位</th><th>薪酬</th><th>状态</th><th></th></tr></thead><tbody>${offers.map((offer) => `<tr><td>${esc(offer.candidate_name)}</td><td>${esc(offer.job_title)}</td><td>${offer.base_salary ? `¥${Number(offer.base_salary).toLocaleString()}` : '—'}</td><td>${badge(offer.status, offer.status === 'accepted' ? 'green' : offer.status === 'declined' ? 'red' : 'gold')}</td><td><a class="btn sm" href="/offers/${esc(offer.id)}" data-link>查看</a></td></tr>`).join('')}</tbody></table></div>` : '<div class="empty-state"><div class="big">◐</div><div>还没有 Offer。</div></div>'}</div>`;
  app.innerHTML = shell('offers', content);
}

async function renderOfferDetail(offerId) {
  let offer;
  try { offer = await api(`/api/offers/${offerId}`); } catch (error) { renderErrorPage('无法打开 Offer', error.message); return; }
  const next = { draft: [['submit', '提交审批']], pending_approval: [['approve', '审批通过']], approved: [['send', '发送 Offer']], sent: [['accept', '候选人接受'], ['decline', '候选人拒绝']] }[offer.status] || [];
  const content = `
    <a class="back-link" href="/offers" data-link>← Offer</a>
    <div class="page-head"><div><div class="eyebrow">Offer</div><h1>${esc(offer.candidate_name)}</h1><div class="sub">${esc(offer.job_title)} · ${esc(offer.status)}</div></div><div class="actions">${v3CanManage() ? next.map(([action, label]) => `<button class="btn ${action === 'approve' || action === 'accept' ? 'primary' : ''}" data-offer-action="${action}">${label}</button>`).join('') : ''}${v3CanManage() && ['draft', 'pending_approval'].includes(offer.status) ? '<button class="btn" data-offer-action="withdraw">撤回</button>' : ''}</div></div>
    <div class="panel"><div class="grid-3">
      <div><div class="small muted">基本薪酬</div><b>${offer.base_salary ? `¥${Number(offer.base_salary).toLocaleString()}` : '—'}</b></div>
      <div><div class="small muted">奖金</div><b>${offer.bonus ? `${offer.bonus} 个月` : '—'}</b></div>
      <div><div class="small muted">股权</div><b>${esc(offer.equity || '—')}</b></div>
      <div><div class="small muted">入职日期</div><b>${esc(offer.start_date || '—')}</b></div>
      <div><div class="small muted">审批</div><b>${esc(offer.approved_by || '—')}</b></div>
      <div><div class="small muted">发送</div><b>${offer.sent_at ? fmtDate(offer.sent_at) : '—'}</b></div>
    </div>${offer.note ? `<p style="margin-top:12px">${esc(offer.note)}</p>` : ''}</div>`;
  app.innerHTML = shell('offers', content);
  document.querySelectorAll('[data-offer-action]').forEach((button) => button.addEventListener('click', async () => {
    button.disabled = true;
    try { await api(`/api/offers/${encodeURIComponent(offerId)}/${button.dataset.offerAction}`, { method: 'POST', body: '{}' }); toast('Offer 状态已更新', 'success'); render(); } catch (error) { toast(error.message, 'error'); button.disabled = false; }
  }));
}

async function renderProposals() {
  let proposals;
  let applications;
  try {
    proposals = (await api('/api/interview-proposals')).proposals;
    applications = (await api('/api/applications')).applications;
  } catch (error) { authErrorMessage(error); return; }
  const interviewer = state.user.role === 'interviewer';
  const content = `
    <div class="page-head"><div><div class="eyebrow">Scheduling</div><h1>面试安排</h1><div class="sub">安排提案 → 确认生成面试会话（含候选人同意链接）；面试官只看自己的场次。</div></div>${v3CanManage() ? '<div class="actions"><button class="btn primary" id="proposal-new">＋ 安排面试</button></div>' : ''}</div>
    <div class="panel">${proposals.length ? `<div class="table-wrap"><table><thead><tr><th>候选人</th><th>职位</th><th>面试官</th><th>时间</th><th>状态</th><th></th></tr></thead><tbody>${proposals.map((proposal) => `<tr><td>${esc(proposal.candidate_name)}</td><td>${esc(proposal.job_title)}</td><td>${esc(proposal.interviewer_name)}</td><td>${fmtDate(proposal.proposed_at)}</td><td>${badge(proposal.status, proposal.status === 'confirmed' ? 'green' : 'gold')}</td><td>${v3CanManage() && proposal.status === 'proposed' ? `<button class="btn sm primary" data-confirm-proposal="${esc(proposal.id)}">确认生成面试</button>` : proposal.session_id ? `<a class="btn sm" href="/sessions/${esc(proposal.session_id)}" data-link>进入面试</a>` : ''}</td></tr>`).join('')}</tbody></table></div>` : `<div class="empty-state"><div class="big">◎</div><div>还没有面试安排。${interviewer ? '' : '从候选人流程安排。'}</div></div>`}</div>`;
  app.innerHTML = shell('scheduling', content);
  document.getElementById('proposal-new')?.addEventListener('click', async () => {
    let users;
    try { users = (await api('/api/users')).users.filter((user) => ['admin', 'recruiter', 'interviewer'].includes(user.role)); } catch (error) { toast(error.message, 'error'); return; }
    modalRoot.innerHTML = `<div class="modal-backdrop" id="proposal-modal"><div class="modal"><div class="modal-head"><div><h2>安排面试</h2></div><button class="modal-close" data-close-modal>×</button></div><div class="modal-body"><form id="proposal-form" class="form-grid"><div class="field full"><label>候选人申请</label><select class="select" id="pf-app">${applications.map((application) => `<option value="${esc(application.id)}">${esc(application.candidate_name)} · ${esc(application.job_title)}</option>`).join('')}</select></div><div class="field"><label>面试官</label><select class="select" id="pf-interviewer">${users.map((user) => `<option value="${esc(user.id)}">${esc(user.name)}</option>`).join('')}</select></div><div class="field"><label>时间</label><input class="input" id="pf-time" type="datetime-local" required /></div><div class="field"><label>时长（分钟）</label><input class="input" id="pf-duration" type="number" value="60" /></div><div class="form-actions full"><button type="button" class="btn" data-close-modal>取消</button><button class="btn primary" type="submit">保存安排</button></div></form></div></div></div>`;
    modalRoot.querySelectorAll('[data-close-modal]').forEach((b) => b.addEventListener('click', closeModal));
    document.getElementById('proposal-form').addEventListener('submit', async (event) => {
      event.preventDefault();
      try {
        await api('/api/interview-proposals', { method: 'POST', body: JSON.stringify({ application_id: document.getElementById('pf-app').value, interviewer_id: document.getElementById('pf-interviewer').value, proposed_at: new Date(document.getElementById('pf-time').value).toISOString(), duration_minutes: Number(document.getElementById('pf-duration').value || 60) }) });
        closeModal(); toast('已保存面试安排', 'success'); render();
      } catch (error) { toast(error.message, 'error'); }
    });
  });
  document.querySelectorAll('[data-confirm-proposal]').forEach((button) => button.addEventListener('click', async () => {
    try {
      const result = await api(`/api/interview-proposals/${encodeURIComponent(button.dataset.confirmProposal)}/confirm`, { method: 'POST', body: '{}' });
      toast('已生成面试会话与同意链接', 'success');
      navigate(`/sessions/${result.session_id}`);
    } catch (error) { toast(error.message, 'error'); }
  }));
}

async function renderBilling() {
  let data;
  try { data = await api('/api/billing'); } catch (error) { if (error.status === 401) { authErrorMessage(error); return; } renderErrorPage('无法查看账单', error.message); return; }
  const content = `
    <div class="page-head"><div><div class="eyebrow">Billing</div><h1>账单与用量</h1><div class="sub">本周期月摊套餐 + AI 小时超额；发票由平台管理员生成/标记收款。租户不可修改计费。</div></div></div>
    <div class="stat-grid">
      <div class="stat-card"><div class="n">¥${Number(data.total_cny).toLocaleString()}</div><div class="l">预计含税</div><div class="h">${esc(data.plan || '—')}</div></div>
      <div class="stat-card"><div class="n">${Number(data.used_ai_hours).toFixed(1)} h</div><div class="l">本周期 AI 小时</div></div>
      <div class="stat-card"><div class="n">${data.invoices.length}</div><div class="l">已生成发票</div></div>
      <div class="stat-card"><div class="n">${fmtDate(data.period_start)}</div><div class="l">周期开始</div></div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>费用明细</h2><div class="sub">月摊套餐 + 超额；不含税小计 ¥${Number(data.subtotal_cny).toLocaleString()}</div></div></div><div class="table-wrap"><table><thead><tr><th>项目</th><th>数量</th><th>单价</th><th>金额</th></tr></thead><tbody>${data.lines.map((line) => `<tr><td>${esc(line.description)}</td><td>${line.quantity}</td><td>¥${Number(line.unit_price_cny).toLocaleString()}</td><td>¥${Number(line.amount_cny).toLocaleString()}</td></tr>`).join('')}</tbody></table></div></div>
    <div class="panel"><div class="panel-head"><div><h2>发票</h2></div></div>${data.invoices.length ? `<div class="table-wrap"><table><thead><tr><th>期间</th><th>金额</th><th>状态</th><th>签发</th></tr></thead><tbody>${data.invoices.map((invoice) => `<tr><td>${esc(invoice.period_start.slice(0, 10))} ~ ${esc(invoice.period_end.slice(0, 10))}</td><td>¥${Number(invoice.total_cny).toLocaleString()}</td><td>${badge(invoice.status, invoice.status === 'paid' ? 'green' : 'gold')}</td><td>${fmtDate(invoice.issued_at)}</td></tr>`).join('')}</tbody></table></div>` : '<div class="empty-state">还没有发票；由平台管理员生成。</div>'}</div>`;
  app.innerHTML = shell('billing', content);
}

async function renderSettings() {
  let settings;
  let sso;
  let keys;
  let mfa;
  try {
    settings = await api('/api/settings');
    sso = await api('/api/sso');
    keys = (await api('/api/api-keys')).keys;
    mfa = await api('/api/auth/mfa');
  } catch (error) { if (error.status === 401) { authErrorMessage(error); return; } renderErrorPage('无法打开企业设置', error.message); return; }
  const content = `
    <div class="page-head"><div><div class="eyebrow">Settings</div><h1>企业设置</h1><div class="sub">限额策略、SSO 预留、API Key 与两步验证；不展示任何密钥明文。</div></div></div>
    <div class="panel"><div class="panel-head"><div><h2>AI 小时限额策略</h2><div class="sub">软限额：继续但预警；硬限额：额度耗尽时阻止 AI 操作。</div></div></div>
      <div class="row"><label class="small">当前：<b>${esc(settings.quota_enforcement)}</b></label><button class="btn sm" data-quota-enforce="soft">软限额</button><button class="btn sm" data-quota-enforce="hard">硬限额</button></div>
    </div>
    <div class="panel"><div class="panel-head"><div><h2>SSO（OIDC 预留）</h2><div class="sub">当前未实现真实登录；配置仅保存意图，不会伪造已接入。</div></div>${badge(sso.configured ? '已配置' : '未配置', sso.configured ? 'green' : 'gray')}</div>
      <form id="sso-form" class="form-grid"><div class="field"><label>Provider</label><input class="input" id="sso-provider" value="${attr(sso.provider || '')}" /></div><div class="field"><label>Issuer</label><input class="input" id="sso-issuer" value="${attr(sso.issuer || '')}" /></div><div class="field"><label>Client ID</label><input class="input" id="sso-client" value="${attr(sso.client_id || '')}" /></div><div class="field"><label>强制 SSO</label><select class="select" id="sso-enforced"><option value="false">否</option><option value="true" ${sso.enforced ? 'selected' : ''}>是</option></select></div><div class="form-actions full"><button class="btn" type="submit">保存 SSO 配置意图</button></div></form>
      <div class="small muted" style="margin-top:8px">需要环境变量：${sso.required_env.map(esc).join('、')}；未配置 Client Secret 时始终显示“未配置”。</div></div>
    <div class="panel"><div class="panel-head"><div><h2>API Keys</h2><div class="sub">只显示一次明文；服务端仅存哈希。</div></div><button class="btn sm primary" id="api-key-new">＋ 新建 API Key</button></div>
      ${keys.length ? `<div class="table-wrap"><table><thead><tr><th>名称</th><th>前缀</th><th>Scopes</th><th>状态</th><th></th></tr></thead><tbody>${keys.map((key) => `<tr><td>${esc(key.name)}</td><td>${esc(key.prefix)}…</td><td>${(key.scopes || []).map(esc).join('、')}</td><td>${badge(key.active ? '有效' : '已撤销', key.active ? 'green' : 'gray')}</td><td>${key.active ? `<button class="btn sm danger" data-revoke-key="${esc(key.id)}">撤销</button>` : ''}</td></tr>`).join('')}</tbody></table></div>` : '<div class="empty-state">还没有 API Key。</div>'}</div>
    <div class="panel"><div class="panel-head"><div><h2>两步验证</h2><div class="sub">当前账号：${mfa.enabled ? '已启用' : '未启用'}</div></div>${mfa.enabled ? '<button class="btn sm" id="mfa-disable">关闭两步验证</button>' : '<button class="btn sm primary" id="mfa-begin">启用两步验证</button>'}</div><div id="mfa-area"></div></div>`;
  app.innerHTML = shell('settings', content);
  document.querySelectorAll('[data-quota-enforce]').forEach((button) => button.addEventListener('click', async () => {
    try { await api('/api/settings', { method: 'PATCH', body: JSON.stringify({ quota_enforcement: button.dataset.quotaEnforce }) }); toast('限额策略已更新', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  }));
  document.getElementById('sso-form')?.addEventListener('submit', async (event) => {
    event.preventDefault();
    try { await api('/api/sso', { method: 'PATCH', body: JSON.stringify({ provider: document.getElementById('sso-provider').value, issuer: document.getElementById('sso-issuer').value, client_id: document.getElementById('sso-client').value, enforced: document.getElementById('sso-enforced').value === 'true' }) }); toast('SSO 意图已保存（尚未实现真实登录）', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  });
  document.getElementById('api-key-new')?.addEventListener('click', () => {
    modalRoot.innerHTML = `<div class="modal-backdrop" id="key-modal"><div class="modal"><div class="modal-head"><div><h2>新建 API Key</h2><div class="sub">明文只显示一次。</div></div><button class="modal-close" data-close-modal>×</button></div><div class="modal-body"><form id="key-form" class="form-grid"><div class="field full"><label>名称</label><input class="input" id="kf-name" required /></div><div class="field full"><label>Scopes</label><input class="input" id="kf-scopes" placeholder="jobs:read, applications:read" /></div><div class="form-actions full"><button type="button" class="btn" data-close-modal>取消</button><button class="btn primary" type="submit">创建</button></div></form><div id="key-result" class="small"></div></div></div></div>`;
    modalRoot.querySelectorAll('[data-close-modal]').forEach((b) => b.addEventListener('click', closeModal));
    document.getElementById('key-form').addEventListener('submit', async (event) => {
      event.preventDefault();
      try {
        const result = await api('/api/api-keys', { method: 'POST', body: JSON.stringify({ name: document.getElementById('kf-name').value, scopes: document.getElementById('kf-scopes').value.split(/[,，\s]+/).filter(Boolean) }) });
        document.getElementById('key-result').innerHTML = `<b>请立即保存：</b><code>${esc(result.key)}</code>`;
        toast('API Key 已创建；明文只显示一次', 'success');
      } catch (error) { toast(error.message, 'error'); }
    });
  });
  document.querySelectorAll('[data-revoke-key]').forEach((button) => button.addEventListener('click', async () => {
    try { await api(`/api/api-keys/${encodeURIComponent(button.dataset.revokeKey)}`, { method: 'DELETE' }); toast('已撤销', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  }));
  document.getElementById('mfa-begin')?.addEventListener('click', async () => {
    try {
      const begin = await api('/api/auth/mfa/begin', { method: 'POST', body: '{}' });
      document.getElementById('mfa-area').innerHTML = `<div class="banner"><span class="ico">i</span><div>用 Authenticator 添加密钥：<code>${esc(begin.secret)}</code></div></div><div class="row"><input class="input" id="mfa-code" placeholder="6 位验证码" /><button class="btn primary" id="mfa-confirm">确认启用</button></div>`;
      document.getElementById('mfa-confirm').addEventListener('click', async () => {
        try { await api('/api/auth/mfa/confirm', { method: 'POST', body: JSON.stringify({ code: document.getElementById('mfa-code').value }) }); toast('两步验证已启用', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
      });
    } catch (error) { toast(error.message, 'error'); }
  });
  document.getElementById('mfa-disable')?.addEventListener('click', async () => {
    try { await api('/api/auth/mfa/disable', { method: 'POST', body: '{}' }); toast('已关闭', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  });
}

// ===== Self-hosted surfaces =====
// Self-hosted surfaces (careers intake, notifications, OIDC clients, SCIM) merged into app.js.

async function renderCareers() {
  let data;
  try { data = await api('/api/public/careers'); } catch (error) { renderErrorPage('无法打开招聘主页', error.message); return; }
  const openJob = data.jobs.find((job) => job.slug === 'xinghe');
  const content = `
    <div class="auth-page">
      <div class="auth-card" style="max-width:760px">
        <div class="auth-brand"><div class="brand-mark">IO</div><div><div class="brand-name">InterviewOS</div><div class="brand-sub">Careers</div></div></div>
        <h1>加入星河科技</h1>
        <p class="lead">在招职位：${data.jobs.length} 个。提交申请即表示你已阅读隐私告知；面试录制/转写/AI 证据将另行征得同意。</p>
        ${data.jobs.map((job) => `<div class="panel" style="box-shadow:none;text-align:left"><div class="row" style="justify-content:space-between"><b>${esc(job.title)}</b><span class="small muted">${esc(job.tenant_name)} · ${esc(job.location || '')}</span></div><div class="actions" style="margin-top:8px"><a class="btn sm primary" href="/careers/${esc(job.slug)}/jobs/${esc(job.id)}" data-link>查看并申请</a></div></div>`).join('')}
        <div class="auth-note">公开申请只收集职位必需信息；不要求登录。企业会按招聘流程联系你。</div>
      </div>
    </div>`;
  app.innerHTML = content;
  void openJob;
}

async function renderCareerJob(tenantSlug, jobId) {
  let data;
  try { data = await api(`/api/public/careers/${encodeURIComponent(tenantSlug)}/jobs/${encodeURIComponent(jobId)}`); } catch (error) { renderErrorPage('无法打开职位', error.message); return; }
  const content = `
    <div class="auth-page">
      <div class="auth-card" style="max-width:820px">
        <div class="auth-brand"><div class="brand-mark">IO</div><div><div class="brand-name">InterviewOS</div><div class="brand-sub">${esc(data.tenant.name)}</div></div></div>
        <h1>${esc(data.job.title)}</h1>
        <p class="lead">${esc(data.job.dept || '')} · ${esc(data.job.location || '')} · ${esc(String(data.job.headcount))} 个 HC</p>
        <div class="panel" style="box-shadow:none;text-align:left"><div class="small muted">职位描述</div><p>${esc(data.job.jd || '—')}</p><div class="small muted">要求</div><ul>${(data.job.requirements || []).map((req) => `<li>${esc(req)}</li>`).join('')}</ul></div>
        <form id="career-form" class="auth-form" style="text-align:left">
          <div class="field"><label for="cf-name">姓名</label><input class="input" id="cf-name" required /></div>
          <div class="field"><label for="cf-email">邮箱</label><input class="input" id="cf-email" type="email" /></div>
          <div class="field"><label for="cf-resume">简历/经历摘要</label><textarea class="textarea" id="cf-resume"></textarea></div>
          <div class="field"><label for="cf-consent"><input type="checkbox" id="cf-consent" /> 我已阅读隐私告知并同意用于本职位评估</label></div>
          <div class="small muted">${esc(data.privacy_notice)}</div>
          <button class="btn primary lg btn-block" type="submit">提交申请</button>
        </form>
        <div id="career-result"></div>
      </div>
    </div>`;
  app.innerHTML = content;
  const form = document.getElementById('career-form');
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    const submit = form.querySelector('button[type="submit"]');
    if (submit.disabled) return;
    submit.disabled = true;
    submit.textContent = '提交中…';
    try {
      const result = await api(`/api/public/careers/${encodeURIComponent(tenantSlug)}/jobs/${encodeURIComponent(jobId)}/apply`, {
        method: 'POST',
        body: JSON.stringify({
          name: document.getElementById('cf-name').value.trim(),
          email: document.getElementById('cf-email').value.trim(),
          resume_text: document.getElementById('cf-resume').value.trim(),
          consent: document.getElementById('cf-consent').checked ? 'granted' : 'none',
        }),
      });
      document.getElementById('career-result').innerHTML = `<div class="banner teal"><span class="ico">✓</span><div><b>申请已提交。</b> ${esc(result.tenant)} · ${esc(result.job)}。企业会按招聘流程联系你。</div></div>`;
      toast('申请已提交', 'success');
    } catch (error) {
      toast(error.message, 'error');
      submit.disabled = false;
      submit.textContent = '提交申请';
    }
  });
}

async function renderNotifications() {
  let rows;
  try { rows = (await api('/api/notifications')).notifications; } catch (error) { authErrorMessage(error); return; }
  const canManage = ['admin', 'recruiter'].includes(state.user.role);
  const content = `
    <div class="page-head"><div><div class="eyebrow">Outbox</div><h1>通知发件箱</h1><div class="sub">自建本地发件箱：不会真的发邮件；用于生成/复制候选人同意链接与面试邀请文案。</div></div></div>
    <div class="banner"><span class="ico">i</span><div>要在职位候选人流程里生成面试邀请，请进入职位详情，在候选人行点击“面试邀请”。本地发件箱只记录待发送/已发送，不接第三方邮件服务。</div></div>
    <div class="panel">${rows.length ? `<div class="table-wrap"><table><thead><tr><th>模板</th><th>收件人</th><th>主题</th><th>状态</th><th></th></tr></thead><tbody>${rows.map((row) => `<tr><td>${esc(row.template)}</td><td>${esc(row.to_email || '—')}</td><td><div class="cell-main">${esc(row.subject)}</div><div class="cell-sub">${esc((row.body || '').slice(0, 90))}</div></td><td>${badge(row.status, row.status === 'sent' ? 'green' : 'gold')}</td><td>${canManage && row.status === 'queued' ? `<button class="btn sm" data-notify-sent="${esc(row.id)}">标记已发送</button>` : ''}</td></tr>`).join('')}</tbody></table></div>` : '<div class="empty-state">还没有通知。</div>'}</div>`;
  app.innerHTML = shell('notifications', content);
  document.querySelectorAll('[data-notify-sent]').forEach((button) => button.addEventListener('click', async () => {
    try { await api(`/api/notifications/${encodeURIComponent(button.dataset.notifySent)}/sent`, { method: 'POST', body: '{}' }); toast('已标记发送', 'success'); render(); } catch (error) { toast(error.message, 'error'); }
  }));
}

// Extend admin settings with self-hosted OIDC/SCIM guidance (API is implemented; UI registration is via settings panel below).
async function renderOidcScim() {
  let clients;
  let keys;
  let scim;
  try {
    clients = (await api('/api/oidc/clients')).clients;
    keys = (await api('/api/sso')).configured;
    scim = { note: 'SCIM token 通过 API 管理：POST /api/scim/token 或 /api/scim/token/rotate。' };
  } catch (error) { authErrorMessage(error); return; }
  const content = `
    <div class="page-head"><div><div class="eyebrow">Identity</div><h1>身份与目录</h1><div class="sub">自建 OIDC（authorization code）与 SCIM-like 目录；不依赖第三方 IdP。</div></div></div>
    <div class="panel"><div class="panel-head"><div><h2>OIDC Clients</h2><div class="sub">创建后把 client_id/client_secret/redirect_uri 配给你的应用。</div></div><button class="btn primary sm" id="oidc-new">＋ 新建 OIDC Client</button></div>
      ${clients.length ? `<div class="table-wrap"><table><thead><tr><th>Client ID</th><th>Redirect URIs</th><th>状态</th></tr></thead><tbody>${clients.map((client) => `<tr><td>${esc(client.client_id)}</td><td>${(client.redirect_uris || []).map(esc).join('<br/>')}</td><td>${badge(client.active ? '有效' : '停用', client.active ? 'green' : 'gray')}</td></tr>`).join('')}</tbody></table></div>` : '<div class="empty-state">还没有 OIDC Client。</div>'}
      <div class="small muted" style="margin-top:8px">Discovery：/api/oidc/.well-known/openid-configuration；授权：GET/POST /api/oidc/authorize；令牌：POST /api/oidc/token。</div></div>
    <div class="panel"><div class="panel-head"><div><h2>SCIM-like 目录</h2><div class="sub">${esc(scim.note)}</div></div><button class="btn sm" id="scim-rotate">生成/轮换 SCIM Token</button></div><div id="scim-result" class="small"></div></div>`;
  app.innerHTML = shell('settings', content);
  document.getElementById('oidc-new')?.addEventListener('click', () => {
    modalRoot.innerHTML = `<div class="modal-backdrop" id="oidc-modal"><div class="modal"><div class="modal-head"><div><h2>新建 OIDC Client</h2><div class="sub">client_secret 只显示一次。</div></div><button class="modal-close" data-close-modal>×</button></div><div class="modal-body"><form id="oidc-form" class="form-grid"><div class="field full"><label>Redirect URI（每行一个）</label><textarea class="textarea" id="of-uris" placeholder="http://localhost:3000/callback"></textarea></div><div class="form-actions full"><button type="button" class="btn" data-close-modal>取消</button><button class="btn primary" type="submit">创建</button></div></form><div id="oidc-result" class="small"></div></div></div></div>`;
    modalRoot.querySelectorAll('[data-close-modal]').forEach((b) => b.addEventListener('click', closeModal));
    document.getElementById('oidc-form').addEventListener('submit', async (event) => {
      event.preventDefault();
      try {
        const result = await api('/api/oidc/clients', { method: 'POST', body: JSON.stringify({ redirect_uris: document.getElementById('of-uris').value.split(/\n/).map((v) => v.trim()).filter(Boolean) }) });
        document.getElementById('oidc-result').innerHTML = `<b>Client ID：</b><code>${esc(result.client_id)}</code><br/><b>Client Secret：</b><code>${esc(result.client_secret)}</code>`;
        toast('OIDC Client 已创建；secret 只显示一次', 'success');
      } catch (error) { toast(error.message, 'error'); }
    });
  });
  document.getElementById('scim-rotate')?.addEventListener('click', async () => {
    try {
      const result = await api('/api/scim/token/rotate', { method: 'POST', body: '{}' });
      document.getElementById('scim-result').innerHTML = `<b>SCIM Token（只显示一次）：</b><code>${esc(result.token)}</code>`;
      toast('SCIM Token 已生成', 'success');
    } catch (error) { toast(error.message, 'error'); }
  });
  void keys;
}
