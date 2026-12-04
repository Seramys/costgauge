import io

JS = 'E:/idea/meter/desktop/frontend/dist/console.js'
CSS = 'E:/idea/meter/desktop/frontend/dist/refine.css'
s = io.open(JS, encoding='utf-8').read()

new_panel = r'''pages.panel = () => {
  const role = ROLE;
  const roleCN = role === 'admin' ? '管理员' : role === 'finance' ? '财务' : '成员';
  const teamName = (D.team && D.team.name) || '本地工作区';
  const r = (D.ranges && D.ranges[state.range]) || { spent: 0, budget: 0, calls: 0, cache: 0 };
  const budget = r.budget || 0;
  const pctUsed = budget ? (r.spent / budget * 100) : 0;
  const tab = state.panelTab || 'overview';
  const TABS = [['overview', '概览'], ['usage', '用量'], ['quota', '额度'], ['agent', 'Agent']];
  const models = (D.models || []).slice(0, 4);
  const projects = (D.projects || []).slice(0, 3);
  const tools = (D.tools || []).slice(0, 5);
  const teamBudgets = (D.teamBudgets || []);
  const bar = (pct) => `<div class="pnl-bar"><i style="width:${Math.max(0, Math.min(100, pct)).toFixed(1)}%"></i></div>`;
  const row = (name, val) => `<div class="pnl-row"><span>${esc(name || '')}</span><b>${val}</b></div>`;
  const none = '<div class="pnl-row"><span>暂无数据</span></div>';

  let body = '';
  if (tab === 'overview') {
    const today = (D.ranges && D.ranges['today']) || {};
    const os = (typeof P !== 'undefined' && P && P.oneShot != null) ? Math.round(P.oneShot) + '%' : '—';
    body = `<div class="pnl-hero"><div class="pnl-lbl">本月已支出</div><div class="pnl-big">${money(r.spent)}<small>${budget ? ' / ' + money(budget) : ''}</small></div>${bar(pctUsed)}<div class="pnl-sub">预算使用 ${pctUsed.toFixed(1)}% · ${r.calls || 0} 次调用 · 缓存命中 ${r.cache || 0}%</div></div>
      <div class="pnl-metrics">
        <div class="pm"><span>今日</span><b>${money(today.spent || 0)}</b></div>
        <div class="pm"><span>一次通过</span><b>${os}</b></div>
        <div class="pm"><span>缓存命中</span><b>${r.cache || 0}%</b></div>
      </div>
      <div class="pnl-sec"><div class="pnl-sec-h">个人 · 最贵模型</div>${models.length ? models.map(m => row(m.n, money(m.v || 0))).join('') : none}</div>`;
  } else if (tab === 'usage') {
    body = `<div class="pnl-sec"><div class="pnl-sec-h">按模型 · 成本</div>${models.length ? models.map(m => row(m.n, money(m.v || 0))).join('') : none}</div>
      <div class="pnl-sec"><div class="pnl-sec-h">按项目</div>${projects.length ? projects.map(p => row(p.n, money(p.v || 0))).join('') : none}</div>`;
  } else if (tab === 'quota') {
    const rows = teamBudgets.map(b => { const used = b.used != null ? b.used : 0; const lim = b.limit != null ? b.limit : 0; const p = lim ? used / lim * 100 : 0; return `<div class="pnl-q"><div class="pnl-q-h"><span>${esc(b.n || '')}</span><b>${money(used)} / ${lim ? money(lim) : '—'}</b></div>${bar(p)}</div>`; }).join('');
    body = `<div class="pnl-hero"><div class="pnl-lbl">本月预算</div><div class="pnl-big">${money(r.spent)}<small>${budget ? ' / ' + money(budget) : ''}</small></div>${bar(pctUsed)}<div class="pnl-sub">已用 ${pctUsed.toFixed(1)}%${budget ? ' · 剩余 ' + money(budget - r.spent) : ''}</div></div>
      ${(role !== 'member' && rows) ? `<div class="pnl-sec"><div class="pnl-sec-h">团队预算</div>${rows}</div>` : ''}`;
  } else {
    body = `<div class="pnl-sec"><div class="pnl-sec-h">Agent · 工具</div>${tools.length ? tools.map(t => row(t.n, money(t.v || 0))).join('') : none}</div>
      <div class="pnl-sec"><div class="pnl-sec-h">运行态</div><div class="pnl-row"><span>已接入工具</span><b>${(D.tools || []).length} 个</b></div><div class="pnl-row"><span>服务端</span><b>${(D.teamLink && D.teamLink.ok) ? '已接入' : '未接入'}</b></div></div>`;
  }

  const tabsHtml = TABS.map(([k, label]) => `<button class="ptab ${tab === k ? 'on' : ''}" data-ptab="${k}">${label}</button>`).join('');
  return `<div class="pnlwrap">
    <div class="pnl-hd"><img src="logo.png?v=2" alt=""><div class="pnl-id"><b>CostGauge</b><span>${roleCN} · ${esc(teamName)}</span></div><button class="pnl-x" onclick="window.close()" aria-label="关闭">✕</button></div>
    <div class="pnl-tabs" id="panelTabs">${tabsHtml}</div>
    ${body}
    <button class="pnl-open" onclick="window.cgOpenMain && window.cgOpenMain()">打开完整控制台 →</button>
  </div>`;
};

'''

start = s.index('pages.panel = () => {')
end = s.index('pages.settings = () => {')
s = s[:start] + new_panel + s[end:]

# bindPanel function + call
if 'function bindPanel()' not in s:
    anchor = 'function afterRender(animate) {'
    bindfn = """function bindPanel(){
  const t = $('#panelTabs');
  if (!t) return;
  t.querySelectorAll('[data-ptab]').forEach(b => b.addEventListener('click', () => { state.panelTab = b.dataset.ptab; render(false); }));
}

function afterRender(animate) {"""
    s = s.replace(anchor, bindfn, 1)

s = s.replace("  applyRoleGate();", "  applyRoleGate();\n  bindPanel();", 1)

io.open(JS, 'w', encoding='utf-8', newline='').write(s)
print('pages.panel upgraded + bindPanel')

css = io.open(CSS, encoding='utf-8').read()
css += """
/* 面板多标签 + 指标 */
.pnl-tabs{display:flex;gap:4px;background:#EFEFF3;border-radius:10px;padding:3px;margin-bottom:12px}
.pnl-tabs .ptab{flex:1;height:30px;border:0;background:transparent;border-radius:8px;font-size:12px;font-weight:650;color:var(--muted);cursor:pointer;transition:background .15s,color .15s}
.pnl-tabs .ptab.on{background:#fff;color:var(--ink);box-shadow:0 1px 3px rgba(0,0,0,.08)}
.pnl-metrics{display:grid;grid-template-columns:1fr 1fr 1fr;gap:8px;margin-bottom:12px}
.pnl-metrics .pm{background:var(--panel);border:1px solid var(--line);border-radius:11px;padding:9px 11px}
.pnl-metrics .pm span{display:block;font-size:10px;color:var(--muted-2);margin-bottom:3px}
.pnl-metrics .pm b{font-size:15px;font-weight:750;letter-spacing:-.02em}
.pnl-q{margin-bottom:10px}
.pnl-q-h{display:flex;justify-content:space-between;font-size:12px;color:var(--muted);margin-bottom:5px}
.pnl-q-h b{color:var(--ink)}
"""
io.open(CSS, 'w', encoding='utf-8', newline='').write(css)
print('panel css appended')
print('DONE')
