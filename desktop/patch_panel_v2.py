import io
JS='E:/idea/meter/desktop/frontend/dist/console.js'
CSS='E:/idea/meter/desktop/frontend/dist/refine.css'
s=io.open(JS,encoding='utf-8').read()

new_panel = 'pages.panel = () => {\n' + r'''  const role = ROLE;
  const roleCN = role === 'admin' ? '管理员' : role === 'finance' ? '财务' : '成员';
  const teamName = (D.team && D.team.name) || '本地工作区';
  const r = (D.ranges && D.ranges[state.range]) || { spent: 0, budget: 0, calls: 0, cache: 0, mom: 0 };
  const budget = r.budget || 0;
  const pctUsed = budget ? (r.spent / budget * 100) : 0;
  const tab = state.panelTab || 'overview';
  const TABS = [['overview', '概览'], ['usage', '用量'], ['quota', '额度'], ['agent', 'Agent']];
  const T = (typeof P !== 'undefined' && P) ? P : {};
  const today = T.today || {};
  const days = (D.days || []).map(x => (x.v != null ? x.v : (x.cost || 0)));
  const models = (D.models || []);
  const projects = (D.projects || []);
  const tools = (D.tools || []);
  const teamBudgets = (D.teamBudgets || []);
  const C = 2 * Math.PI * 26;
  const donut = (pct, label) => {
    const p = Math.max(0, Math.min(100, pct));
    const off = (C * (1 - p / 100)).toFixed(1);
    return `<div class="p-donut"><svg width="76" height="76" viewBox="0 0 64 64"><circle cx="32" cy="32" r="26" fill="none" stroke="var(--line-soft)" stroke-width="7"/><circle class="p-ring" cx="32" cy="32" r="26" fill="none" stroke="var(--accent)" stroke-width="7" stroke-linecap="round" stroke-dasharray="${C.toFixed(1)}" stroke-dashoffset="${off}" data-off="${off}" transform="rotate(-90 32 32)"/><text x="32" y="37" text-anchor="middle" font-size="13" font-weight="750" fill="var(--ink)">${Math.round(p)}%</text></svg>${label ? `<div class="p-donut-lbl">${label}</div>` : ''}</div>`;
  };
  const share = (v, total) => total > 0 ? (v / total * 100) : 0;
  const mrow = (name, val, total) => `<div class="p-row"><span class="p-nm">${esc(name || '')}</span><span class="p-cv">${money(val || 0)}</span></div><div class="p-hbar"><i style="width:${share(val, total).toFixed(1)}%"></i></div>`;
  let body = '';
  if (tab === 'overview') {
    const momVal = r.mom != null ? r.mom : 0;
    const momCls = momVal >= 0 ? 'up' : 'down';
    const last12 = days.slice(-12);
    const dayMax = Math.max(1, ...(last12.length ? last12 : [1]));
    const bars = (last12.length ? last12 : [0]).map(v => `<i style="height:${Math.max(6, v / dayMax * 100).toFixed(0)}%"></i>`).join('');
    const totalModel = models.reduce((s2, m) => s2 + (m.v || 0), 0);
    const mrows = models.slice(0, 4).map(m => mrow(m.n, m.v, totalModel)).join('');
    body = `<div class="p-hero"><div class="p-hero-l"><div class="pnl-lbl">本月已支出</div><div class="p-big">${money(r.spent)}<small>/${money(budget)}</small></div><div class="p-delta ${momCls}">${momVal >= 0 ? '▲' : '▼'} ${Math.abs(momVal)}% 较上月</div></div>${donut(pctUsed, '预算')}</div>
      <div class="p-spark">${sparkSVG(days.length > 1 ? days : [0, 0], 'var(--accent)')}</div>
      <div class="p-metrics"><div class="pm"><span>今日</span><b>${money(today.cost || 0)}</b></div><div class="pm"><span>昨日</span><b>${money(today.yesterday || 0)}</b></div><div class="pm"><span>7 日均</span><b>${money(today.avg7 || 0)}</b></div><div class="pm"><span>预测月底</span><b>${money((T.projected && T.projected.cost) || 0)}</b></div></div>
      <div class="p-sec"><div class="p-sec-h">每日支出 · 近 12 天</div><div class="p-bars">${bars}</div></div>
      <div class="p-sec"><div class="p-sec-h">最贵模型</div>${mrows || '<div class="p-row"><span class="p-nm">暂无数据</span></div>'}</div>`;
  } else if (tab === 'usage') {
    const totalModel = models.reduce((s2, m) => s2 + (m.v || 0), 0);
    const totalProj = projects.reduce((s2, p) => s2 + (p.v || 0), 0);
    const mrows = models.slice(0, 6).map(m => mrow(m.n, m.v, totalModel)).join('');
    const prows = projects.slice(0, 5).map(p => mrow(p.n, p.v, totalProj)).join('');
    body = `<div class="p-metrics"><div class="pm"><span>调用</span><b>${(r.calls || 0).toLocaleString()}</b></div><div class="pm"><span>缓存命中</span><b>${r.cache || 0}%</b></div><div class="pm"><span>模型</span><b>${models.length}</b></div><div class="pm"><span>项目</span><b>${projects.length}</b></div></div>
      <div class="p-sec"><div class="p-sec-h">按模型 · 成本占比</div>${mrows || '<div class="p-row"><span class="p-nm">暂无数据</span></div>'}</div>
      <div class="p-sec"><div class="p-sec-h">按项目 · 成本占比</div>${prows || '<div class="p-row"><span class="p-nm">暂无数据</span></div>'}</div>`;
  } else if (tab === 'quota') {
    const rows = teamBudgets.map(b => { const u = b.used != null ? b.used : 0, l = b.limit != null ? b.limit : 0; const p = l ? u / l * 100 : 0; return `<div class="p-row"><span class="p-nm">${esc(b.n || '')}</span><span class="p-cv">${money(u)} / ${l ? money(l) : '—'}</span></div><div class="p-hbar"><i style="width:${Math.min(100, p).toFixed(1)}%"></i></div>`; }).join('');
    body = `<div class="p-hero"><div class="p-hero-l"><div class="pnl-lbl">本月预算</div><div class="p-big">${money(r.spent)}<small>/${money(budget)}</small></div><div class="p-delta">剩余 ${money(Math.max(0, budget - r.spent))}</div></div>${donut(pctUsed, '已用')}</div>
      ${(role !== 'member') ? `<div class="p-sec"><div class="p-sec-h">团队预算</div>${rows || '<div class="p-row"><span class="p-nm">暂无团队预算</span></div>'}</div>` : `<div class="p-sec"><div class="p-sec-h">个人预算</div><div class="p-row"><span class="p-nm">本月额度</span><span class="p-cv">${money(budget)}</span></div></div>`}`;
  } else {
    const totalTool = tools.reduce((s2, t) => s2 + (t.v || 0), 0);
    const trows = tools.slice(0, 7).map(t => mrow(t.n, t.v, totalTool)).join('');
    body = `<div class="p-sec"><div class="p-sec-h">Agent · 工具用量</div>${trows || '<div class="p-row"><span class="p-nm">暂无数据</span></div>'}</div>
      <div class="p-sec"><div class="p-sec-h">运行态</div><div class="p-row"><span class="p-nm">已接入工具</span><span class="p-cv">${tools.length} 个</span></div><div class="p-row"><span class="p-nm">服务端</span><span class="p-cv">${(D.teamLink && D.teamLink.ok) ? '已接入' : '未接入'}</span></div><div class="p-row"><span class="p-nm">当前角色</span><span class="p-cv">${roleCN}</span></div></div>`;
  }
  const tabsHtml = TABS.map(([k, label]) => `<button class="ptab ${tab === k ? 'on' : ''}" data-ptab="${k}">${label}</button>`).join('');
  return `<div class="pnlwrap">
    <div class="pnl-hd"><img src="logo.png?v=2" alt=""><div class="pnl-id"><b>CostGauge</b><span>${roleCN} · ${esc(teamName)}</span></div><button class="pnl-x" onclick="window.close()" aria-label="关闭">✕</button></div>
    <div class="pnl-tabs" id="panelTabs">${tabsHtml}</div>
    <div class="p-body">${body}</div>
    <button class="pnl-open" onclick="window.cgOpenMain && window.cgOpenMain()">打开完整控制台 →</button>
  </div>`;
};

'''
start=s.index('pages.panel = () => {')
end=s.index('pages.settings = () => {')
s=s[:start]+new_panel+s[end:]

# enhance bindPanel (replace existing)
old_bind = """function bindPanel(){
  const t = $('#panelTabs');
  if (!t) return;
  t.querySelectorAll('[data-ptab]').forEach(b => b.addEventListener('click', () => { state.panelTab = b.dataset.ptab; render(false); }));
}"""
new_bind = """function bindPanel(){
  const t = $('#panelTabs');
  if (t) t.querySelectorAll('[data-ptab]').forEach(b => b.addEventListener('click', () => { state.panelTab = b.dataset.ptab; render(false); }));
  document.querySelectorAll('.p-ring').forEach(el => {
    const off = el.getAttribute('data-off');
    const c = parseFloat(el.getAttribute('stroke-dasharray')) || 0;
    el.style.strokeDashoffset = c;
    requestAnimationFrame(() => { el.style.strokeDashoffset = off; });
  });
}"""
if old_bind in s:
    s=s.replace(old_bind,new_bind,1)
else:
    print('WARN bindPanel old not found, appending ring anim separately')
    s=s.replace("  bindPanel();","  bindPanel();",1)

io.open(JS,'w',encoding='utf-8',newline='').write(s)
print('pages.panel v2 + bindPanel ring anim')

css=io.open(CSS,encoding='utf-8').read()
css += """
/* 富面板 v2：图表与动画 */
.p-body{display:block}
.p-hero{display:flex;align-items:center;justify-content:space-between;gap:12px;background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:14px 16px;margin-bottom:10px}
.p-big{font-size:30px;font-weight:800;letter-spacing:-.03em;margin-top:3px}
.p-big small{font-size:13px;color:var(--muted-2);font-weight:600}
.p-delta{font-size:11px;font-weight:700;margin-top:5px;color:var(--muted)}
.p-delta.up{color:#C92A2A}.p-delta.down{color:#0B8F5A}
.p-donut{position:relative;display:grid;place-items:center}
.p-ring{transition:stroke-dashoffset .9s cubic-bezier(.22,1,.36,1)}
.p-donut-lbl{position:absolute;bottom:-14px;font-size:9.5px;color:var(--muted-2)}
.p-spark{margin:-4px 0 8px}
.p-spark svg{width:100%;height:36px}
.p-metrics{display:grid;grid-template-columns:repeat(4,1fr);gap:7px;margin-bottom:10px}
.p-metrics .pm{background:var(--panel);border:1px solid var(--line);border-radius:10px;padding:8px 9px;min-width:0}
.p-metrics .pm span{display:block;font-size:9.5px;color:var(--muted-2);margin-bottom:2px;white-space:nowrap}
.p-metrics .pm b{font-size:13.5px;font-weight:750;letter-spacing:-.02em;white-space:nowrap}
.p-sec{background:var(--panel);border:1px solid var(--line);border-radius:13px;padding:12px 14px;margin-bottom:10px}
.p-sec-h{font-size:11px;font-weight:750;color:var(--ink-2);margin-bottom:9px}
.p-row{display:flex;justify-content:space-between;gap:8px;font-size:12px;color:var(--muted);margin-top:6px}
.p-row .p-nm{color:var(--ink-2);overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.p-row .p-cv{color:var(--ink);font-weight:650;white-space:nowrap}
.p-hbar{height:6px;border-radius:99px;background:var(--line-soft);overflow:hidden;margin-top:4px}
.p-hbar i{display:block;height:100%;border-radius:99px;background:linear-gradient(90deg,var(--accent),#E7B98A);transform-origin:left;animation:pGrow .7s cubic-bezier(.22,1,.36,1) both}
@keyframes pGrow{from{transform:scaleX(0)}to{transform:scaleX(1)}}
.p-bars{display:flex;align-items:flex-end;gap:5px;height:64px}
.p-bars i{flex:1;min-height:4px;border-radius:4px 4px 2px 2px;background:var(--accent);opacity:.85;transform-origin:bottom;animation:pGrowY .7s cubic-bezier(.22,1,.36,1) both}
@keyframes pGrowY{from{transform:scaleY(0)}to{transform:scaleY(1)}}
"""
io.open(CSS,'w',encoding='utf-8',newline='').write(css)
print('CSS v2 appended; DONE')
