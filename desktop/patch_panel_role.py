import io

JS = 'E:/idea/meter/desktop/frontend/dist/console.js'
CSS = 'E:/idea/meter/desktop/frontend/dist/refine.css'

s = io.open(JS, encoding='utf-8').read()

# 1) ROLE / IS_PANEL / allowed after NAV array
nav_end = """  { g:'分析', items:[
    { id:'compare', n:'周期对比', ic:'compare' },
    { id:'settings', n:'设置', ic:'gear' }
  ]}
];"""
assert s.count(nav_end) == 1, ('nav_end', s.count(nav_end))
role_block = nav_end + """

/* 角色门控 + 面板模式 */
let ROLE = 'admin';
const ROLE_ALLOW = {
  member: new Set(['overview','usage','sessions','prs','spend','models','optimize','plans','compare','settings']),
  finance: new Set(['overview','spend','budgets','reconcile','audit','plans','settings','compare'])
};
function allowed(id){ return ROLE === 'admin' || (ROLE_ALLOW[ROLE] ? ROLE_ALLOW[ROLE].has(id) : true); }
const IS_PANEL = (function(){ try { return new URLSearchParams(location.search).get('panel') === '1'; } catch(e){ return false; } })();"""
s = s.replace(nav_end, role_block, 1)

# 2) applyRoleGate function before afterRender
anchor_ar = "function afterRender(animate) {"
assert s.count(anchor_ar) == 1
gate_fn = """function applyRoleGate(){
  if (ROLE === 'admin') return;
  $$('.nav[data-page]').forEach(b => { if (!allowed(b.dataset.page)) b.style.display = 'none'; });
  $$('.navgroup').forEach(g => { const any = Array.from(g.querySelectorAll('.nav[data-page]')).some(b => b.style.display !== 'none'); if (!any) g.style.display = 'none'; });
  $$('#topnav .tk[data-group]').forEach(tk => { const grp = NAV.find(x => x.g === tk.dataset.group); const any = grp && grp.items.some(it => allowed(it.id)); if (!any) tk.style.display = 'none'; });
  $$('#subnav .sk[data-page]').forEach(b => { if (!allowed(b.dataset.page)) b.style.display = 'none'; });
}

function afterRender(animate) {"""
s = s.replace(anchor_ar, gate_fn, 1)

# call applyRoleGate at end of afterRender (after static reveal line)
sr = "  if (new URLSearchParams(location.search).get('static') === '1') $$('.reveal').forEach(el => el.classList.add('in'));"
assert s.count(sr) == 1, ('sr', s.count(sr))
s = s.replace(sr, sr + "\n  applyRoleGate();", 1)

# 3) gotoPage guard
gp = "function gotoPage(id) {\n  if (!pages[id]) return;"
assert s.count(gp) == 1
s = s.replace(gp, "function gotoPage(id) {\n  if (!pages[id]) return;\n  if (!allowed(id)) return;", 1)

# 4) pages.panel before pages.settings
ps = "pages.settings = () => {"
assert s.count(ps) == 1
panel = r"""pages.panel = () => {
  const r = (D.ranges && D.ranges[state.range]) || { spent:0, budget:0, calls:0, cache:0 };
  const budget = r.budget || 0;
  const pctUsed = budget ? (r.spent / budget * 100) : 0;
  const topModels = (D.models || []).slice(0, 3);
  const teamName = (D.team && D.team.name) || '本地工作区';
  const roleCN = ROLE === 'admin' ? '管理员' : ROLE === 'finance' ? '财务' : '成员';
  let teamBlock = '';
  if (ROLE !== 'member') {
    const tb = (D.teamBudgets || []).slice(0, 3).map(b => `<div class="pnl-row"><span>${esc(b.n || '')}</span><b>${b.used != null ? money(b.used) : '—'} / ${b.limit != null ? money(b.limit) : '—'}</b></div>`).join('');
    const alerts = (D.teamAlerts || []).length;
    teamBlock = `<div class="pnl-sec"><div class="pnl-sec-h">团队 <span>${esc(teamName)}</span></div>${tb || '<div class="pnl-row"><span>暂无团队预算</span></div>'}<div class="pnl-row"><span>告警</span><b>${alerts} 条</b></div></div>`;
  }
  const models = topModels.map(m => `<div class="pnl-row"><span>${esc(m.n || '')}</span><b>${money(m.v || 0)}</b></div>`).join('');
  return `<div class="pnlwrap">
    <div class="pnl-hd"><img src="logo.png?v=2" alt=""><div class="pnl-id"><b>CostGauge</b><span>${roleCN} · ${esc(teamName)}</span></div><button class="pnl-x" onclick="window.close()" aria-label="关闭">✕</button></div>
    <div class="pnl-hero"><div class="pnl-lbl">本月已支出</div><div class="pnl-big">${money(r.spent)}<small>${budget ? ' / ' + money(budget) : ''}</small></div><div class="pnl-bar"><i style="width:${Math.min(100, pctUsed).toFixed(1)}%"></i></div><div class="pnl-sub">预算使用 ${pctUsed.toFixed(1)}% · ${r.calls || 0} 次调用 · 缓存命中 ${r.cache || 0}%</div></div>
    <div class="pnl-sec"><div class="pnl-sec-h">个人</div>${models || '<div class="pnl-row"><span>暂无模型数据</span></div>'}</div>
    ${teamBlock}
    <button class="pnl-open" onclick="window.cgOpenMain && window.cgOpenMain()">打开完整控制台 →</button>
  </div>`;
};

pages.settings = () => {"""
s = s.replace(ps, panel, 1)

# 5) init: IS_PANEL + role fetch near bottom
init_old = "initTheme();\nrender(false);\nsyncRangeInd();\nwindow.addEventListener('resize', syncRangeInd);"
assert s.count(init_old) == 1, ('init', s.count(init_old))
init_new = """initTheme();
if (IS_PANEL) { document.body.classList.add('is-panel'); state.page = 'panel'; }
render(false);
syncRangeInd();
window.addEventListener('resize', syncRangeInd);
fetch('/api/me').then(r => r.ok ? r.json() : null).then(m => { if (m && m.role) { ROLE = m.role; D.role = m.role; if (!allowed(state.page)) { state.page = 'overview'; } render(false); } }).catch(() => {});"""
s = s.replace(init_old, init_new, 1)

io.open(JS, 'w', encoding='utf-8', newline='').write(s)
print('console.js patched')

# CSS append
css = io.open(CSS, encoding='utf-8').read()
css += """

/* ===== 托盘面板模式（Electron 独立面板窗口 ?panel=1） ===== */
body.is-panel{background:var(--bg)}
body.is-panel .app{display:block !important;height:100vh;padding:0 !important;gap:0 !important;grid-template-columns:none !important}
body.is-panel .side,body.is-panel .topnav,body.is-panel .subnav,body.is-panel .status,body.is-panel .top{display:none !important}
body.is-panel .content{display:block;height:100vh;gap:0}
body.is-panel .main{height:100vh;border:0 !important;border-radius:0 !important;padding:0 !important;background:var(--bg) !important;overflow-y:auto}
.pnlwrap{padding:16px 16px 18px;color:var(--ink)}
.pnl-hd{display:flex;align-items:center;gap:10px;margin-bottom:14px}
.pnl-hd img{width:30px;height:30px;object-fit:contain}
.pnl-id{flex:1;min-width:0}
.pnl-id b{display:block;font-size:14px;font-weight:750}
.pnl-id span{display:block;font-size:10.5px;color:var(--muted-2);margin-top:1px}
.pnl-x{width:26px;height:26px;border:0;background:transparent;color:var(--muted);border-radius:7px;cursor:pointer;font-size:13px}
.pnl-x:hover{background:var(--hover);color:var(--ink)}
.pnl-hero{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:14px 15px;margin-bottom:12px}
.pnl-lbl{font-size:10.5px;letter-spacing:.12em;text-transform:uppercase;color:var(--muted-2);font-weight:650}
.pnl-big{font-size:30px;font-weight:780;letter-spacing:-.03em;margin-top:4px}
.pnl-big small{font-size:14px;color:var(--muted-2);font-weight:600}
.pnl-bar{height:7px;border-radius:99px;background:var(--line-soft);margin-top:10px;overflow:hidden}
.pnl-bar i{display:block;height:100%;background:var(--accent);border-radius:99px}
.pnl-sub{font-size:10.5px;color:var(--muted);margin-top:8px}
.pnl-sec{background:var(--panel);border:1px solid var(--line);border-radius:14px;padding:12px 14px;margin-bottom:12px}
.pnl-sec-h{font-size:11px;font-weight:750;color:var(--ink-2);margin-bottom:8px;display:flex;justify-content:space-between}
.pnl-sec-h span{color:var(--muted-2);font-weight:600}
.pnl-row{display:flex;justify-content:space-between;font-size:12px;color:var(--muted);padding:5px 0}
.pnl-row b{color:var(--ink)}
.pnl-open{width:100%;height:38px;border:0;border-radius:11px;background:var(--ink);color:#fff;font-size:13px;font-weight:650;cursor:pointer}
.pnl-open:hover{opacity:.9}
"""
io.open(CSS, 'w', encoding='utf-8', newline='').write(css)
print('refine.css patched')
print('DONE')
