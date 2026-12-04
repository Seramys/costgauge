/* Meter Desktop · 团队数据桥接
   Wails 桥或 --serve 的 /api/team 拉取 TeamSnapshot，回填 D 后重渲染。
   未接入服务端时保持空态（不注入任何演示数据）。
   浏览器直接打开静态页时拉取失败，静默保持空态。 */
(function () {
  const app = () => (window.go && window.go.main && window.go.main.App) ? window.go.main.App : null;

  const ROLES = { admin: '管理员', finance: '财务', member: '成员' };

  function num(v) { const n = Number(v); return isFinite(n) ? n : 0; }

  function actorName(a) {
    const kind = String(a.actorKind || '');
    if (kind === 'bootstrap' || kind === 'system' || kind === 'console') return '系统';
    if (kind === 'sso') return 'SSO 用户';
    if (kind === 'device' || kind === 'enroll') return '设备 …' + String(a.actor || '').slice(-4);
    if (a.actor === 'anonymous') return '匿名';
    return String(a.actor || '—').slice(-8);
  }

  function scopeCN(b) {
    const t = b.target ? ' · ' + b.target : '';
    return ({ team: '全团队', project: '项目', member: '成员', tool: '工具', model: '模型', global: '全局' }[b.scope] || b.scope) + t;
  }

  function applyTeam(t) {
    if (!t || !t.available) {
      D.teamLink = { ok: false, note: (t && t.note) || '' };
      return false;
    }
    D.teamLink = { ok: true };

    const seats = t.seats || {};
    D.team = {
      name: (t.team && t.team.name) || '团队',
      plan: seats.plan || (t.team && t.team.plan) || 'Team',
      seats: num(seats.seats),
      activeSeats: num(seats.active),
      pricePerSeat: num(seats.pricePerSeat) || 6,
      sso: !!t.sso,
      monthly: num(seats.monthly)
    };

    // 成员 = users × usage(by=member) × member 预算（日限额）
    const usage = {};
    (t.usageRows || []).forEach(r => { usage[r.name] = r; });
    const mb = {};
    (t.budgets || []).forEach(b => {
      if (b.scope === 'member' && b.target) mb[b.target] = b;
    });
    D.members = (t.users || []).map(u => {
      const ur = usage[u.name] || {};
      const b = mb[u.name] || mb[u.email] || null;
      const cost = Math.round(num(u.costUsd) * 100) / 100;
      const pct = b && num(b.limit) > 0 ? cost / num(b.limit) * 100 : 0;
      return {
        n: u.name || u.email || '—',
        email: u.email || '',
        role: u.role || 'member',
        active: u.active !== false,
        r: (u.projects || []).join(' · ') || (u.role === 'admin' ? '管理' : '—'),
        team: (u.projects || []).join(' · ') || '—',
        t: ROLES[u.role] || '成员',
        v: cost,
        share: num(ur.share),
        mom: 0,
        calls: num(ur.calls),
        tokens: ur.inputTokens ? fmtTk(num(ur.inputTokens) + num(ur.outputTokens) + num(ur.cacheReadTokens)) : '—',
        dailyLimit: b ? num(b.limit) : null,
        budgetPct: Math.round(pct)
      };
    }).sort((a, b) => b.v - a.v);

    // 未归因（没有成员绑定的设备事件）留给支出页
    const unattr = (t.usageRows || []).find(r => !r.name);
    const attrShare = (t.usageRows || []).filter(r => r.name).reduce((s, r) => s + num(r.share), 0);
    D.usageAttr = { share: Math.round(attrShare * 10) / 10, unattrUsd: unattr ? num(unattr.costUsd) : 0 };

    // 团队预算
    D.teamBudgets = (t.budgets || []).map(b => ({
      n: b.name || b.id,
      scope: scopeCN(b),
      scopeRaw: b.scope,
      target: b.target || '',
      period: b.period === 'day' ? '每日' : '月度',
      total: num(b.limit),
      used: null,
      th: num(b.warn) + '%',
      block: !!b.block,
      st: 'ok',
      owner: String(b.createdBy || '').startsWith('tk_') ? '管理员' : (String(b.createdBy || '') === 'system' ? '系统' : String(b.createdBy || ''))
    }));
    // 预算状态从告警事件回填；team-scope 的已用 = 对账账本
    (t.alerts || []).forEach(a => {
      const b = (D.teamBudgets || []).find(x => x.n === a.subject);
      if (b) b.st = a.severity === 'critical' ? 'risk' : 'warn';
    });
    if (t.reconcile) {
      const ledger = Math.round(num(t.reconcile.ledgerCashUSD) * 100) / 100;
      D.teamBudgets.forEach(b => { if (b.scopeRaw === 'team') b.used = ledger; });
    }

    // 告警与规则
    D.teamAlerts = (t.alerts || []).slice();
    D.alertRules = t.alertRules || [];

    // 审计（哈希链）
    D.audits = (t.audit || []).map(a => ({
      t: fmtT(a.time),
      who: actorName(a),
      act: a.action || '—',
      obj: a.object || '—',
      res: a.result || 'success',
      ip: a.ip || '—'
    }));
    D.auditSeq = num(t.auditSeq);
    D.auditVerified = t.auditVerified === undefined ? null : !!t.auditVerified;

    // 策略（签名信封 → 本地只读展示）
    if (t.policies && t.policies.payload) {
      const p = t.policies.payload;
      D.policyMeta = {
        version: num(p.version),
        updatedAt: p.updatedAt,
        updatedBy: p.updatedBy,
        notBefore: p.notBefore,
        notAfter: p.notAfter,
        keyId: t.policies.keyId || '',
        budgetsHash: p.budgetsHash || '',
        note: p.note || ''
      };
      state.policies = (p.rules || []).map(r => ({
        n: r.name || r.id,
        d: r.desc || ('签名规则 · 匹配 ' + (typeof r.value === 'object' ? JSON.stringify(r.value) : (r.value || '—'))),
        scope: '全团队',
        on: !!r.enabled,
        hits: null,
        action: r.action || '—',
        value: typeof r.value === 'object' ? JSON.stringify(r.value) : String(r.value || '—'),
        updated: p.updatedAt
      }));
    } else {
      D.policyMeta = null;
      state.policies = [];
    }

    // 对账 / 归因
    D.recon = t.reconcile || null;
    D.yield = t.yield || null;

    // PR 行：yield.members 有明细才映射（服务端当前只回汇总）
    D.prs = ((t.yield && t.yield.members) || []).flatMap(m => (m.prs || []).map(p => ({
      id: '#' + (p.number || p.id), repo: p.repo || m.name, t: p.title || '—', m: m.name,
      ai: p.tool || '—', calls: num(p.calls), cm: num(p.comments), v: num(p.costUsd),
      state: p.state || 'merged'
    })));

    // 头部工作区名 / 当前用户（无 id 依赖，按类目取）
    try {
      const ws = document.querySelector('.ws-line b');
      if (ws) ws.textContent = D.team.name;
      const wm = document.querySelector('.ws-meta');
      if (wm) wm.textContent = String(t.serverUrl || '').replace(/^https?:\/\//, '') + ' · 已连接';
      const admin = (t.users || []).find(u => u.role === 'admin') || (t.users || [])[0];
      if (admin) {
        const nm = admin.name || '?';
        const av = document.getElementById('avatarBtn');
        if (av) av.textContent = nm[0];
        const ua = document.querySelector('.um-avatar');
        if (ua) ua.textContent = nm[0];
        const un = document.querySelector('.um-head b');
        if (un) un.textContent = admin.name || '';
        const ue = document.querySelector('.um-head span');
        if (ue) ue.textContent = admin.email || '';
      }
    } catch (e) {}

    // 导航徽标 = 真实计数
    setBadge('budgets', (D.teamAlerts || []).length, true);
    setBadge('optimize', (D.findings || []).length, false);
    return true;
  }

  function setBadge(id, n, bad) {
    for (const g of NAV) for (const it of g.items) {
      if (it.id === id) { it.b = n ? String(n) : ''; it.bc = bad ? 'bad' : undefined; }
    }
  }

  async function getTeam(period) {
    const a = app();
    if (a) return await a.TeamSnapshot(period || '');
    const r = await fetch('/api/team' + (period ? '?period=' + encodeURIComponent(period) : ''));
    if (!r.ok) throw new Error('HTTP ' + r.status);
    return await r.json();
  }

  async function refreshTeam(period) {
    try {
      const t = await getTeam(period);
      const ok = applyTeam(t);
      if (typeof render === 'function') render(true);
      if (ok) console.info('[meter] 团队数据已载入 · ' + ((t.team && t.team.name) || ''));
    } catch (e) {
      console.warn('[meter] 团队数据拉取失败（保持空态）', e);
    }
  }

  // 测试钩子：预览工具可注入 TeamSnapshot JSON，走与运行时相同的渲染路径
  window.__meterApplyTeam = function (json) {
    const ok = applyTeam(json);
    if (typeof render === 'function') render(true);
    return ok;
  };
  window.__meterRefreshTeam = refreshTeam;

  function bind() {
    const r = document.getElementById('refreshBtn');
    if (r) r.addEventListener('click', () => setTimeout(() => refreshTeam(), 300));
  }

  let tries = 0;
  function wait() {
    const http = location.protocol === 'http:' || location.protocol === 'https:';
    if (app() || http) {
      setTimeout(() => refreshTeam(), 150); // 让 live.js 的个人快照先渲染
      bind();
      return;
    }
    if (++tries > 20) return;
    setTimeout(wait, 100);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', wait);
  else wait();
})();
