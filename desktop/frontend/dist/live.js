/* Meter Desktop · 真实数据接入
   在 Wails 运行时把 Go 侧聚合结果写回页面数据，然后重新渲染。
   浏览器直接打开时静默跳过，保留示例数据。 */
(function () {
  const app = () => (window.go && window.go.main && window.go.main.App) ? window.go.main.App : null;

  const PALETTE = ['#E8590C', '#1C5DD6', '#2B8A3E', '#52525B', '#A1A1AA', '#8B5CF6', '#0891B2', '#B45309'];

  function fmtTokens(n) {
    n = Number(n) || 0;
    if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
    if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K';
    return String(n);
  }

  function vendorOf(name) {
    const n = String(name || '').toLowerCase();
    if (n.includes('claude')) return 'Anthropic';
    if (n.includes('gpt') || n.includes('o3') || n.includes('o4') || n.includes('codex')) return 'OpenAI';
    if (n.includes('gemini')) return 'Google';
    if (n.includes('composer') || n.includes('cursor')) return 'Cursor';
    if (n.includes('deepseek')) return 'DeepSeek';
    if (n.includes('kimi') || n.includes('moonshot')) return 'Moonshot';
    if (n.includes('qwen')) return 'Alibaba';
    if (n.includes('mistral')) return 'Mistral';
    if (n.includes('llama')) return 'Meta';
    return '其他';
  }

  function cacheHit(r) {
    const denom = (Number(r.inputTokens) || 0) + (Number(r.cacheReadTokens) || 0);
    return denom > 0 ? Math.round((Number(r.cacheReadTokens) || 0) / denom * 100) : 0;
  }

  function fmtTime(iso) {
    const d = new Date(iso);
    if (isNaN(d.getTime())) return '—';
    const p = d.getMonth() + 1, q = d.getDate();
    return p + '/' + q + ' ' + String(d.getHours()).padStart(2, '0') + ':' + String(d.getMinutes()).padStart(2, '0');
  }

  function dur(a, b) {
    const d = (new Date(b).getTime() - new Date(a).getTime()) / 60000;
    if (!isFinite(d) || d <= 0) return '—';
    if (d >= 60) return Math.round(d / 60) + ' 小时';
    return Math.round(d) + ' 分钟';
  }

  function sameDay(iso, md) {
    if (!iso || !md) return false;
    const d = new Date(iso);
    return (d.getMonth() + 1) + '/' + d.getDate() === String(md).replace(/^0/, '');
  }

  function apply(s) {
    const sum = s.summary || {};
    const prev = s.previous || {};
    const mom = Number(prev.costUsd) > 0 ? (Number(sum.costUsd) - Number(prev.costUsd)) / Number(prev.costUsd) * 100 : 0;
    const budget = Number((s.range && s.range.budget) || 0);
    const r = D.ranges[state.range] || (D.ranges[state.range] = {});
    r.label = s.label || r.label;
    r.spent = Math.round(Number(sum.costUsd) || 0);
    r.budget = Math.round(budget);
    r.calls = Number(sum.calls) || 0;
    r.sessions = Number(sum.sessions) || 0;
    r.cache = Math.round(Number(sum.cacheHit) || 0);
    r.mom = Math.round(mom * 10) / 10;
    r.avg = Math.round(Number(sum.avgPerDay) || 0);
    r.proj = Math.round(Number(s.forecast) || 0);

    const days = s.days || [];
    if (days.length) {
      D.days = days.map(d => ({ d: d.date, w: '', v: Math.round(Number(d.cost) || 0), calls: Number(d.calls) || 0, hot: false }));
    }

    D.models = (s.models || []).map(m => ({
      n: m.name || '未知模型',
      vendor: vendorOf(m.name),
      inp: Number(m.inputPrice) || 0,
      out: Number(m.outputPrice) || 0,
      tokens: fmtTokens((Number(m.inputTokens) || 0) + (Number(m.outputTokens) || 0) + (Number(m.cacheReadTokens) || 0)),
      cache: cacheHit(m),
      oneShot: Math.round(Number(m.oneShot) || 0),
      v: Math.round((Number(m.cost) || 0) * 100) / 100,
      share: Math.round((Number(m.share) || 0) * 10) / 10,
      calls: Number(m.calls) || 0,
      fit: (Number(m.share) || 0) > 40 ? '集中' : '推荐'
    }));

    D.projects = (s.projects || []).map((p, i) => ({
      n: p.name || '未归类',
      v: Math.round((Number(p.cost) || 0) * 100) / 100,
      share: Math.round((Number(p.share) || 0) * 10) / 10,
      tokens: fmtTokens((Number(p.inputTokens) || 0) + (Number(p.outputTokens) || 0) + (Number(p.cacheReadTokens) || 0)),
      mom: 0, team: '本机', budget: 0, status: 'ok',
      color: PALETTE[i % PALETTE.length]
    }));

    D.tools = (s.tools || []).map(t => ({
      n: t.name || '未命名',
      v: Math.round((Number(t.cost) || 0) * 100) / 100,
      share: Math.round((Number(t.share) || 0) * 10) / 10,
      calls: Number(t.calls) || 0,
      tokens: fmtTokens((Number(t.inputTokens) || 0) + (Number(t.outputTokens) || 0) + (Number(t.cacheReadTokens) || 0)),
      trend: 0
    }));

    D.sessions = (s.sessions || []).map(x => ({
      id: x.id,
      t: fmtTime(x.start),
      m: x.tool || '本机',
      tool: x.tool || '—',
      proj: x.project || '未归类',
      model: (x.models && x.models[0]) || '—',
      inp: fmtTokens(x.inputTokens),
      out: fmtTokens(x.outputTokens),
      cache: cacheHit(x) + '%',
      v: Math.round((Number(x.costUsd) || 0) * 100) / 100,
      dur: dur(x.start, x.end),
      calls: Number(x.calls) || 0,
      ok: (Number(x.costUsd) || 0) > 20 ? 'bad' : (Number(x.costUsd) || 0) > 8 ? 'warn' : 'ok'
    }));

    D.findings = (s.findings || []).map(f => ({
      id: f.id,
      lvl: f.level || '低',
      t: f.title || f.id,
      desc: f.desc || '',
      v: Math.round(Number(f.saveUsd) || 0),
      tokens: '',
      act: '',
      cmd: f.command || ''
    }));
    if (!D.findings.length) D.findings = [];

    D.budgets = (s.budgets || []).map(b => ({
      n: b.name || '全团队',
      scope: b.scope || '工作区',
      period: b.period === 'day' ? '每日' : '月度',
      total: Number(b.limit) || 0,
      used: Math.round((Number(b.spent) || 0) * 100) / 100,
      th: '80%',
      st: b.over ? 'risk' : b.warn ? 'warn' : 'ok',
      owner: ''
    }));

    const last = days[days.length - 1] || { cost: 0, calls: 0 };
    const prevDay = days[days.length - 2] || { cost: 0 };
    const week = days.slice(-7);
    const avg7 = week.length ? week.reduce((a, b) => a + (Number(b.cost) || 0), 0) / week.length : 0;
    let streak = 0;
    for (let i = days.length - 1; i >= 0; i--) {
      if ((Number(days[i].cost) || 0) > 0) streak++;
      else break;
    }
    const lastDate = days.length ? days[days.length - 1].date : '';
    const todaySessions = (s.sessions || []).filter(x => sameDay(x.start, lastDate)).length;

    P.today = {
      cost: Math.round((Number(last.cost) || 0) * 100) / 100,
      calls: Number(last.calls) || 0,
      sessions: todaySessions,
      streak: streak,
      yesterday: Math.round((Number(prevDay.cost) || 0) * 100) / 100,
      avg7: Math.round(avg7 * 100) / 100,
      vs: Number(prevDay.cost) > 0 ? Math.round((Number(last.cost) - Number(prevDay.cost)) / Number(prevDay.cost) * 100) : 0
    };
    P.mtd = { cost: Math.round((Number(sum.costUsd) || 0) * 100) / 100, delta: r.mom };
    P.projected = {
      cost: Math.round((Number(s.forecast) || 0) * 100) / 100,
      remaining: Math.max(0, Math.round(((Number(s.forecast) || 0) - (Number(sum.costUsd) || 0)) * 100) / 100)
    };
    P.days = days.map(d => Math.round((Number(d.cost) || 0) * 100) / 100);
    if (P.days.length < 2) P.days = [0, ...P.days];
    P.oneShot = Math.round(Number(s.oneShot) || 0);
    P.models = D.models;
    P.projects = D.projects;
    P.sessions = D.sessions.slice(0, 12).map(x => ({
      t: x.t, proj: x.proj, model: x.model, calls: x.calls, v: x.v, dur: x.dur, ok: x.ok
    }));
    P.activity = (s.categories || []).slice(0, 4).map(c => ({
      n: c.name || '未分类',
      v: Math.round((Number(c.cost) || 0) * 100) / 100,
      share: Math.round((Number(c.share) || 0) * 10) / 10
    }));
  }

  const PERIODS = { day: 'day', w7: '7d', w30: '30d', month: 'month', m6: '6m', life: 'life' };

  function syncRange() {
    $$('#rangeSeg button').forEach(b => b.classList.toggle('on', b.dataset.r === state.range));
    if (typeof syncRangeInd === 'function') syncRangeInd();
  }

  async function getSnap(period) {
    const a = app();
    if (a) return a.Snapshot(period);
    const r = await fetch('/api/snapshot?period=' + encodeURIComponent(period));
    if (!r.ok) throw new Error('HTTP ' + r.status);
    return r.json();
  }

  async function refresh(period) {
    try {
      const snap = await getSnap(PERIODS[period] || period || state.range);
      if (snap.events === 0 && state.range !== 'life') {
        state.range = 'life';
        syncRange();
        return refresh('life');
      }
      apply(snap);
      if (typeof state.policies === 'object') state.policies = state.policies || [];
      state.budgets = D.budgets.map(b => ({ ...b }));
      render(true);
      if (typeof toast === 'function') console.info('[meter] 已载入真实数据 · ' + snap.label + ' · ' + snap.events + ' 条事件');
    } catch (e) {
      console.warn('[meter] 拉取真实数据失败', e);
    }
  }

  function bind() {
    $$('#rangeSeg button').forEach(b => b.addEventListener('click', () => setTimeout(() => refresh(b.dataset.r), 20)));
    const r = $('#refreshBtn');
    if (r) r.addEventListener('click', async () => {
      const a = app();
      try {
        if (a) await a.Scan();
        else await fetch('/api/scan', { method: 'POST' });
      } catch (e) { console.warn('[meter] 扫描失败', e); }
      refresh(state.range);
    });
  }

  let tries = 0;
  function wait() {
    const http = location.protocol === 'http:' || location.protocol === 'https:';
    if (app() || http) {
      refresh(state.range);
      bind();
      return;
    }
    if (++tries > 20) return;
    setTimeout(wait, 100);
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', wait);
  else wait();

  /* 自动刷新：窗口可见、无输入聚焦时每 45s 拉最新快照；
     仅在事件/调用数变化时重渲染，并保留滚动位置——无需手动刷新。 */
  let __autoSig = '';
  async function autoRefresh() {
    if (document.hidden) return;
    const ae = document.activeElement;
    if (ae && (ae.tagName === 'INPUT' || ae.tagName === 'TEXTAREA' || ae.isContentEditable)) return;
    try {
      const snap = await getSnap(PERIODS[state.range] || state.range);
      const sig = (snap.events || 0) + '|' + ((snap.summary && snap.summary.calls) || 0) + '|' + snap.label;
      if (sig === __autoSig) return;
      __autoSig = sig;
      const m = document.getElementById('main');
      const sc = m ? m.scrollTop : 0;
      apply(snap);
      state.budgets = D.budgets.map(b => ({ ...b }));
      render(false);
      if (m) m.scrollTop = sc;
    } catch (e) {}
  }
  setInterval(autoRefresh, 45000);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) autoRefresh(); });
  window.addEventListener('focus', autoRefresh);
})();