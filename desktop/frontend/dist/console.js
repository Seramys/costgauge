/* ============================================================
   Meter Console — 数据 + 渲染
   ============================================================ */

const $ = s => document.querySelector(s);
const $$ = s => [...document.querySelectorAll(s)];
const money = v => '$' + Number(v).toLocaleString('en-US');
const pct = v => Number(v).toFixed(1) + '%';

/* ---------------- 数据 ----------------
   演示数据已清空（2026-12-03）：团队页全部来自服务端真实数据
   （live-team.js 拉取 TeamSnapshot 后回填 D）。未接入时显示空态，
   不再展示任何虚构的人名 / 项目 / 金额。 */
const D = {
  team: { name: '', seats: 0, budget: 0 },
  teamLink: { ok: false, note: '' },
  teamBudgets: [],
  teamAlerts: [],
  alertRules: [],
  policyMeta: null,
  recon: null,
  yield: null,
  auditSeq: 0,
  auditVerified: null,
  ranges: {
    day:   { label:'今日', spent:0, budget:0, calls:0, sessions:0, cache:0, mom:0, avg:0, proj:0 },
    w7:    { label:'7 天', spent:0, budget:0, calls:0, sessions:0, cache:0, mom:0, avg:0, proj:0 },
    w30:   { label:'30 天',spent:0, budget:0, calls:0, sessions:0, cache:0, mom:0, avg:0, proj:0 },
    month: { label:'本月', spent:0, budget:0, calls:0, sessions:0, cache:0, mom:0, avg:0, proj:0 },
    m6:    { label:'6 月', spent:0, budget:0, calls:0, sessions:0, cache:0, mom:0, avg:0, proj:0 },
    life:  { label:'全部', spent:0, budget:0, calls:0, sessions:0, cache:0, mom:0, avg:0, proj:null }
  },
  projects: [],
  members: [],
  models: [],
  tools: [],
  connectors: [
    { id:'cc', n:'Claude Code', type:'本地 Agent', status:'ok', sync:'实时', last:'—', today:0, v:0, scope:'token · 模型 · 项目 · 会话元数据', cmd:'meter link', note:'通过本地 CLI 读取 ~/.claude 的用量记录，不上传内容。' }
  ],
  days: [],
  sessions: [],
  prs: [],
  findings: [],
  budgets: [],
  policies: [],
  audits: [],
  plans: [
    { n:'Starter', price:0, unit:'/ 人 / 月', seats:'最多 5 人', feats:['个人用量看板','2 个连接器','7 天数据保留','社区支持'], now:false },
    { n:'Team', price:6, unit:'/ 人 / 月', seats:'最多 50 人', feats:['全部治理能力','无限连接器','13 个月保留','预算告警与对账','SSO / SCIM'], now:true },
    { n:'Business', price:12, unit:'/ 人 / 月', seats:'不限', feats:['私有化部署','审计与合规导出','自定义策略引擎','专属支持','SLA 99.9%'], now:false }
  ]
};

/* ---------------- 状态 ---------------- */
const state = {
  page: 'overview',
  range: 'month',
  usageTab: 'people',
  compareDim: 'people',
  drawer: null,
  filters: { q:'', team:'all', tool:'all' },
  resolved: new Set(),
  reconciled: new Set(),
  budgets: D.budgets.map(b => ({ ...b })),
  connectors: D.connectors.map(c => ({ ...c })),
  policies: D.policies.map(p => ({ ...p }))
};

/* ---------------- 个人版数据 ---------------- */
const P = {
  today: { cost: 26.81, calls: 398, sessions: 4, streak: 75, yesterday: 145.30, avg7: 497.22, vs: -82 },
  mtd: { cost: 7509.94, delta: -41 },
  projected: { cost: 11715.95, remaining: 4206.01 },
  days: [1125.65, 842.10, 361.22, 498.40, 1125.65, 640.20, 412.80, 288.40, 742.10, 986.50, 512.30, 684.90, 1125.65, 820.40, 466.20, 398.10, 724.60, 512.80, 145.30],
  projects: [
    { n:'codeburn', v:13.09, share:48.8 },
    { n:'helios', v:8.42, share:31.4 },
    { n:'nova', v:4.18, share:15.6 },
    { n:'scripts', v:2.11, share:7.9 }
  ],
  models: [
    { n:'Claude Sonnet 4.5', v:12.40, share:46.3, oneShot:96, cache:88, calls:186 },
    { n:'GPT-5.1', v:8.20, share:30.6, oneShot:92, cache:76, calls:112 },
    { n:'Claude Opus 4.5', v:4.60, share:17.2, oneShot:90, cache:64, calls:42 },
    { n:'Composer 1.5', v:1.61, share:6.0, oneShot:88, cache:0, calls:58 }
  ],
  activity: [
    { n:'Coding', v:13.09, share:48.8 },
    { n:'Conversation', v:13.05, share:48.6 },
    { n:'Feature Dev', v:0.92, share:3.4 }
  ],
  coreTools: [['Read',1284],['Edit',642],['Bash',388],['Grep',264],['Write',198]],
  shell: [['git status',96],['npm test',74],['ls',68],['git diff',54],['npm run build',32]],
  mcp: [['filesystem',214],['github',142],['playwright',88]],
  skills: [['tdd',42],['review',28],['docs',14]],
  sessions: [
    { t:'11/21 09:12', proj:'codeburn', model:'Sonnet 4.5', calls:64, v:4.82, dur:'38 分钟', ok:'ok' },
    { t:'11/21 08:40', proj:'helios', model:'GPT-5.1', calls:42, v:3.10, dur:'24 分钟', ok:'ok' },
    { t:'11/20 22:10', proj:'codeburn', model:'Opus 4.5', calls:88, v:6.40, dur:'52 分钟', ok:'bad' },
    { t:'11/20 16:02', proj:'nova', model:'Sonnet 4.5', calls:36, v:2.62, dur:'19 分钟', ok:'ok' },
    { t:'11/20 11:24', proj:'scripts', model:'Composer 1.5', calls:22, v:1.12, dur:'11 分钟', ok:'ok' },
    { t:'11/19 17:48', proj:'helios', model:'Sonnet 4.5', calls:48, v:3.48, dur:'28 分钟', ok:'ok' }
  ]
};

function sparkSVG(vals, tone) {
  const W = 140, H = 36, pad = 4;
  const max = Math.max(...vals), min = Math.min(...vals);
  const step = (W - pad * 2) / (vals.length - 1);
  const pts = vals.map((v, i) =>
    `${(pad + i * step).toFixed(1)},${(H - pad - ((v - min) / (max - min || 1)) * (H - pad * 2)).toFixed(1)}`
  ).join(' ');
  return `<svg width="140" height="36" viewBox="0 0 ${W} ${H}" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" style="color:${tone || 'var(--accent)'};overflow:visible"><polyline points="${pts}"/></svg>`;
}

function areaSVG(vals) {
  const W = 1000, H = 190, pl = 34, pr = 12, pt = 10, pb = 24;
  const max = Math.max(...vals) * 1.12;
  const step = (W - pl - pr) / Math.max(1, vals.length - 1);
  const x = i => pl + i * step;
  const y = v => H - pb - (v / max) * (H - pt - pb);
  const line = vals.map((v, i) => `${i ? 'L' : 'M'}${x(i).toFixed(1)} ${y(v).toFixed(1)}`).join(' ');
  const area = `${line} L${x(vals.length - 1).toFixed(1)} ${H - pb} L${pl} ${H - pb} Z`;
  const grid = [0, .25, .5, .75, 1].map(k => {
    const gy = pt + k * (H - pt - pb);
    return `<line x1="${pl}" x2="${W - pr}" y1="${gy}" y2="${gy}" stroke="var(--line-soft)" stroke-width="1"/>`;
  }).join('');
  const dots = vals.map((v, i) => `<circle cx="${x(i).toFixed(1)}" cy="${y(v).toFixed(1)}" r="1.8" fill="var(--accent)"/>`).join('');
  return `<div class="chart" style="height:190px">
    <svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="width:100%;height:190px">
      ${grid}<path d="${area}" fill="var(--accent)" opacity=".07"/>
      <path d="${line}" fill="none" stroke="var(--accent)" stroke-width="1.6" stroke-linejoin="round"/>
      ${dots}
    </svg>
  </div>`;
}

/* ---------------- 图标 ---------------- */
const IC = {
  grid:'<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>',
  bars:'<path d="M4 20V10M10 20V4M16 20v-7M22 20V7"/>',
  list:'<path d="M4 6h16M4 12h16M4 18h10"/>',
  git:'<circle cx="6" cy="6" r="2.4"/><circle cx="6" cy="18" r="2.4"/><circle cx="18" cy="12" r="2.4"/><path d="M6 8.4v7.2M8.4 6h4.2a3 3 0 0 1 3 3v.6"/>',
  wallet:'<rect x="3" y="6" width="18" height="13" rx="2"/><path d="M3 10h18M16 14h2"/>',
  cpu:'<rect x="7" y="7" width="10" height="10" rx="1.5"/><path d="M10 3v2M14 3v2M10 19v2M14 19v2M3 10h2M3 14h2M19 10h2M19 14h2"/>',
  spark:'<path d="M12 3l1.9 5.4L19 10l-5.1 1.6L12 17l-1.9-5.4L5 10l5.1-1.6z"/>',
  bell:'<path d="M18 9a6 6 0 1 0-12 0c0 5-2 6-2 6h16s-2-1-2-6"/><path d="M10 20h4"/>',
  check:'<path d="M4 12.5l5 5L20 6.5"/>',
  shield:'<path d="M12 3l8 3v6c0 5-3.4 8-8 9-4.6-1-8-4-8-9V6z"/>',
  clock:'<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/>',
  users:'<circle cx="9" cy="8" r="3.2"/><path d="M3.5 19c0-3.2 2.5-5.4 5.5-5.4s5.5 2.2 5.5 5.4"/><path d="M16 5.5a3 3 0 0 1 0 5.6M17.5 13.8c2 .6 3.4 2.4 3.4 4.7"/>',
  plug:'<path d="M9 3v5M15 3v5M6 8h12v3a6 6 0 0 1-12 0zM12 17v4"/>',
  card:'<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M3 10h18"/>',
  compare:'<path d="M7 4v16M17 4v16M4 9h6M14 15h6"/>',
  gear:'<circle cx="12" cy="12" r="3"/><path d="M12 3v2M12 19v2M3 12h2M19 12h2M5.6 5.6L7 7M17 17l1.4 1.4M18.4 5.6L17 7M7 17l-1.4 1.4"/>',
  plus:'<path d="M12 5v14M5 12h14"/>',
  down:'<path d="M6 9l6 6 6-6"/>',
  right:'<path d="M9 6l6 6-6 6"/>',
  copy:'<rect x="9" y="9" width="11" height="11" rx="1.5"/><path d="M5 15V5a1 1 0 0 1 1-1h9"/>',
  filter:'<path d="M4 5h16l-6 7v6l-4 2v-8z"/>',
  refresh:'<path d="M20 11a8 8 0 1 0-2.3 5.7"/><path d="M20 4v7h-7"/>',
  warn:'<path d="M12 4l9 16H3z"/><path d="M12 10v4M12 17.5v.1"/>',
  bolt:'<path d="M13 3L5 14h6l-1 7 8-11h-6z"/>'
};
const icon = (n, s = 15) => `<svg width="${s}" height="${s}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${IC[n] || IC.grid}</svg>`;

/* ---------------- 导航 ---------------- */
const NAV = [

  { g:'监控', items:[
    { id:'overview', n:'总览', ic:'grid' },
    { id:'usage', n:'用量', ic:'bars' },
    { id:'sessions', n:'会话', ic:'list' },
    { id:'prs', n:'PR 与评审', ic:'git' },
    { id:'spend', n:'支出', ic:'wallet' },
    { id:'models', n:'模型', ic:'cpu' }
  ]},
  { g:'治理', items:[
    { id:'optimize', n:'优化建议', ic:'spark', b:'6' },
    { id:'budgets', n:'预算告警', ic:'bell', b:'2', bc:'bad' },
    { id:'reconcile', n:'月度对账', ic:'check' },
    { id:'policies', n:'策略', ic:'shield' },
    { id:'audit', n:'审计日志', ic:'clock' }
  ]},
  { g:'团队', items:[
    { id:'team', n:'成员与权限', ic:'users' },
    { id:'connectors', n:'数据接入', ic:'plug', b:'1', bc:'bad' },
    { id:'plans', n:'套餐与额度', ic:'card' }
  ]},
  { g:'分析', items:[
    { id:'compare', n:'周期对比', ic:'compare' },
    { id:'settings', n:'设置', ic:'gear' }
  ]}
];

/* 角色门控 + 面板模式 */
let ROLE = 'admin';
const ROLE_ALLOW = {
  member: new Set(['overview','usage','sessions','prs','spend','models','optimize','plans','compare','settings']),
  finance: new Set(['overview','spend','budgets','reconcile','audit','plans','settings','compare'])
};
function allowed(id){ if (id === 'panel') return true; return ROLE === 'admin' || (ROLE_ALLOW[ROLE] ? ROLE_ALLOW[ROLE].has(id) : true); }
const IS_PANEL = (function(){ try { return new URLSearchParams(location.search).get('panel') === '1'; } catch(e){ return false; } })();

const TITLES = {

  overview:['总览','工作区本月支出、预算与异常一屏看完'],
  usage:['用量','按人 / 项目 / 模型 / 工具拆开，每一分钱都能落到去处'],
  sessions:['会话','每条 Agent 会话的用量、成本与效率，不含对话内容'],
  prs:['PR 与评审','AI 参与的合并请求与代码评审成本'],
  spend:['支出','按维度分摊账单，给财务一份可对账的明细'],
  models:['模型','各模型的单价、用量、缓存命中与替换建议'],
  optimize:['优化建议','可执行的省钱动作，按影响排序'],
  budgets:['预算告警','团队、项目、个人三级预算与阈值告警'],
  reconcile:['月度对账','预算 vs 实际，逐项核对并导出给财务'],
  policies:['策略','模型、预算、数据外发与 Agent 行为的红线'],
  audit:['审计日志','谁在什么时候改了什么，全部留痕'],
  team:['成员与权限','席位、角色、日限额与用量'],
  connectors:['数据接入','把各个 Agent 和账单接进来，是数据的第一入口'],
  plans:['套餐与额度','席位、功能与账单'],
  compare:['周期对比','本期 vs 上期，找出增量来自哪里'],
  settings:['设置','工作区、数据保留、API Key 与导出']
};

/* ---------------- 组件 ---------------- */
function rangeSegHTML() {
  const opts = [['day','今日'],['w7','7 天'],['w30','30 天'],['month','本月'],['m6','6 月'],['life','全部']];
  return `<div class="seg" id="rangeSeg"><span class="ind" id="rangeInd"></span>${opts.map(([r,n]) =>
    `<button data-r="${r}" class="${state.range===r?'on':''}">${n}</button>`).join('')}</div>`;
}

function pageHead(title, desc, actions) {
  return `<div class="page-head">
    <div class="tt">
      <div class="eyebrow">成本治理</div>
      <h1>${title}</h1>
      <div class="desc">${desc}</div>
    </div>
    <div class="actions">${rangeSegHTML()}${actions || ''}</div>
  </div>`;
}

function kpiRow(items) {
  return `<div class="kpis">${items.map((x,i) => `
    <div class="kpi reveal">
      <div class="k">${x.k}${x.badge ? ` <span class="tag ${x.badgeCls||'plain'}">${x.badge}</span>` : ''}</div>
      <div class="v">${x.v}${x.s ? `<small>${x.s}</small>` : ''}</div>
      <div class="d ${x.dcls||''}">${x.d || ''}</div>
    </div>`).join('')}</div>`;
}

function card(title, sub, body, right, cls) {
  return `<div class="card ${cls||''}">
    <div class="card-h"><h3>${title}</h3>${sub?`<span class="sub">${sub}</span>`:''}${right?`<div class="right">${right}</div>`:''}</div>
    ${body}
  </div>`;
}

function bar(v, cls, tone) { return `<div class="bar ${cls||''}"><i class="${tone||''}" style="width:${Math.min(100,v)}%"></i></div>`; }
function miniBar(v, cls) { return `<span class="mini-bar"><i class="${cls||''}" style="width:${Math.min(100,v)}%"></i></span>`; }

function chartHTML(labels, vals, prev) {
  const W = 660, H = 176, PL = 34, PR = 10, PT = 12, PB = 22;
  const all = vals.concat(prev || []);
  const max = Math.max(...all) * 1.18 || 1;
  const step = (W - PL - PR) / Math.max(1, labels.length - 1);
  const y = v => H - PB - (v / max) * (H - PT - PB);
  const line = arr => arr.map((v, i) => `${i ? 'L' : 'M'}${(PL + i * step).toFixed(1)} ${y(v).toFixed(1)}`).join(' ');
  const pts = vals.map((v, i) => `<circle class="pt" cx="${(PL + i * step).toFixed(1)}" cy="${y(v).toFixed(1)}" r="2.2"/>`).join('');
  const grid = [0, .25, .5, .75, 1].map(k => {
    const gy = PT + k * (H - PT - PB);
    const gv = Math.round(max * (1 - k));
    return `<line class="gl" x1="${PL}" x2="${W-PR}" y1="${gy}" y2="${gy}"/><text class="axis" x="${PL-7}" y="${gy+3}" text-anchor="end">${gv}</text>`;
  }).join('');
  const xl = labels.map((l, i) => (i % Math.ceil(labels.length / 6) === 0 || i === labels.length - 1)
    ? `<text class="axis" x="${(PL + i * step).toFixed(1)}" y="${H-6}" text-anchor="middle">${l}</text>` : '').join('');
  const hits = vals.map((v, i) => {
    const x = PL + i * step - step / 2;
    return `<rect class="hit" x="${Math.max(PL-2,x).toFixed(1)}" y="${PT}" width="${step.toFixed(1)}" height="${H-PT-PB}"
      data-l="${labels[i]}" data-v="${v}"/>`;
  }).join('');
  return `<div class="chart" id="mainChart">
    <svg viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="height:176px">
      ${grid}
      ${prev ? `<path class="ln2" d="${line(prev)}"/>` : ''}
      <path class="ln" d="${line(vals)}"/>
      ${pts}${hits}
      ${xl}
    </svg>
    <div class="tip" id="chartTip"></div>
  </div>`;
}

function rowHTML(r, click) {
  return `<tr class="${click?'click':''}" ${r.draw?`data-draw="${r.draw}" data-id="${r.id}"`:''}>
      ${r.cells.map(c => `<td class="${c.cls||''}">${c.v}</td>`).join('')}
    </tr>`;
}

function tableHTML(cols, rows, opts) {
  const tid = opts && opts.tbodyId ? ` id="${opts.tbodyId}"` : '';
  return `<div class="tbl-wrap"><table class="tbl">
    <thead><tr>${cols.map(c => `<th class="${c.cls||''}">${c.n}</th>`).join('')}</tr></thead>
    <tbody${tid}>${rows.map(r => rowHTML(r, opts && opts.click)).join('')}</tbody>
  </table></div>`;
}

function statusTag(st) {
  const map = { ok:['正常','ok'], warn:['预警','warn'], risk:['超支风险','bad'], bad:['超支','bad'], idle:['待授权','warn'] };
  const x = map[st] || ['正常','ok'];
  return `<span class="tag ${x[1]}">${x[0]}</span>`;
}

/* ---- 真实数据辅助：服务端字符串直接进 innerHTML 前先转义 ---- */
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;' }[c]));

function fmtT(iso) {
  if (!iso) return '—';
  const d = new Date(iso);
  if (isNaN(d.getTime())) return '—';
  const mm = String(d.getMonth() + 1).padStart(2, '0');
  const dd = String(d.getDate()).padStart(2, '0');
  return `${mm}/${dd} ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function fmtTk(n) {
  n = Number(n) || 0;
  if (n >= 1e6) return (n / 1e6).toFixed(1) + 'M';
  if (n >= 1e3) return (n / 1e3).toFixed(1) + 'K';
  return String(n);
}

/* 未接入团队服务端时的统一空态卡片 */
function linkEmpty(hint) {
  return `<div class="empty-state"><div class="es-ico">${icon('users',18)}</div>
    <b>未接入团队服务端</b>
    <span>${hint || '执行 <code>meter link --server &lt;地址&gt; --token &lt;令牌&gt;</code> 后，这里显示真实团队数据'}</span></div>`;
}

/* 数据为空但已接入时的空态行 */
function emptyRows(cols, hint) {
  return tableHTML(cols, [], {}) + `<div class="empty-state" style="padding:26px 16px"><b>暂无数据</b><span>${hint || '还没有任何记录'}</span></div>`;
}

/* ---------------- 页面 ---------------- */
const pages = {};

/* 1. 总览 */
pages.overview = () => {
  const r = D.ranges[state.range];
  const labels = ['01','04','07','10','13','16','19'];
  const vals = [118, 302, 96, 422, 538, 468, 358];
  const prev = [96, 248, 86, 342, 402, 318, 318];
  const heat = D.days.map(d => {
    const lv = d.v > 480 ? 'l4' : d.v > 380 ? 'l3' : d.v > 240 ? 'l2' : d.v > 150 ? 'l1' : '';
    return `<i class="${lv}" data-day="${d.d}" data-v="${d.v}" title="${d.d} · ${money(d.v)}"></i>`;
  }).join('');
  const os = P.oneShot == null ? 100 : Math.round(P.oneShot);
  const ch = Math.round(D.ranges[state.range].cache || 0);
  const eff = Math.round(os * 0.6 + ch * 0.4);
  const grade = eff >= 85 ? 'A' : eff >= 70 ? 'B' : 'C';
  return pageHead('总览', '工作区本月支出、预算与异常一屏看完', `
      <button class="btn" data-act="export">${icon('down',13)} 导出</button>
      <button class="btn primary" data-act="goto-connectors">${icon('plus',13)} 接入数据源</button>
    `) + `
    ${kpiRow([
      { k:'已支出', v:money(r.spent), s:`/ ${money(r.budget)}`, d:`较上期 <b class="${r.mom>=0?'up':'down'}">${r.mom>=0?'+':''}${r.mom}%</b>`, badge:'实时', badgeCls:'ok' },
      { k:'预算使用', v:pct(r.spent/8000*100), d:`剩余 ${money(8000-r.spent)} · 距今 11 天` },
      { k:'预计月底', v:money(8930), d:`<span class="up">超出 ${money(930)}</span>`, badge:'预警', badgeCls:'warn' },
      { k:'日均 / 会话', v:money(r.avg), d:`${r.calls.toLocaleString()} 次调用 · ${r.cache}% 缓存命中` }
    ])}

    <div class="grid g21 mb16">
      ${card('今日 · 2026-11-21', `${P.today.calls} calls · 至少 ${P.today.sessions} 条会话`, `
        <div class="card-b">
          <div class="lead">
            <div>
              <div class="lead-num num">${money(P.today.cost)}</div>
              <div class="lead-sub">${P.today.calls} calls · 至少 ${P.today.sessions} 条会话</div>
            </div>
            <span class="tag ok">${P.today.streak} 天连续</span>
          </div>
          <div class="stat-inline">
            <div class="si"><span>昨日</span><b class="num">${money(P.today.yesterday)}</b></div>
            <div class="si"><span>7 日均</span><b class="num">${money(P.today.avg7)}</b></div>
            <div class="si"><span>较昨日</span><b class="num down">${P.today.vs}%</b></div>
          </div>
          <div class="hr"></div>
          <div class="heat-head">
            <span class="cap">每日活跃</span>
            <span class="tag acc">130 个活跃天</span>
          </div>
          <div class="heat wide">${Array.from({length:84},(_,i)=>{
            const v=((i*37)%11)/11;
            const lv=v>.78?'l4':v>.56?'l3':v>.32?'l2':v>.12?'l1':'';
            return `<i class="${lv}" title="day ${i+1}"></i>`;
          }).join('')}</div>
          <div class="heat-x wide" style="margin-top:6px">
            <span>8月</span><span></span><span></span><span>9月</span><span></span><span></span><span></span><span>10月</span><span></span><span></span><span>11月</span><span></span>
          </div>
        </div>`, `<span class="tag ok">${P.today.streak} 天连续</span>`)}
      ${card('效率', '按用量与缓存测算', `
        <div class="card-b">
          <div class="ring-row">
            <div class="ring">
              <svg width="104" height="104" viewBox="0 0 104 104">
                <circle cx="52" cy="52" r="44" fill="none" stroke="var(--line-soft)" stroke-width="4"/>
                <circle cx="52" cy="52" r="44" fill="none" stroke="var(--accent)" stroke-width="4" stroke-linecap="round" stroke-dasharray="276" stroke-dashoffset="${Math.round(276*(1-eff/100))}"/>
              </svg>
              <div class="ring-txt"><div><b class="num">${eff}</b><span>/ 100</span></div></div>
            </div>
            <div class="ring-col">
              <div class="mini-rows">
                <div><div class="mr-head"><span>一次通过</span><b class="num">${os}%</b></div>${bar(os,'thin')}</div>
                <div><div class="mr-head"><span>缓存命中</span><b class="num">${ch}%</b></div>${bar(ch,'thin')}</div>
                <div><div class="mr-head"><span>浪费</span><b class="num">$0.00</b></div>${bar(0,'thin')}</div>
              </div>
            </div>
          </div>
          <div class="hr"></div>
          <div class="kv"><span>评级</span><b><span class="tag ok">${grade}</span></b></div>
          <div class="kv"><span>最贵会话</span><b>${P.sessions && P.sessions[0] ? money(P.sessions[0].v) : '—'}</b></div>
        </div>`)}
    </div>

    <div class="grid g2 mb16">
      ${card('本月至今', '11/01 — 11/21', `
        <div class="card-b">
          <div class="lead">
            <div><div class="lead-num sm num">${money(P.mtd.cost)}</div><div class="lead-sub"><span class="down">↓ 41%</span> 较上月同期</div></div>
            ${sparkSVG(P.days, 'var(--accent)')}
          </div>
          <div class="card-link"><button class="btn sm ghost" data-page="spend">看支出明细 →</button></div>
        </div>`)}
      ${card('预计本月', '按当前速度', `
        <div class="card-b">
          <div class="lead">
            <div><div class="lead-num sm num">${money(P.projected.cost)} <em>估</em></div><div class="lead-sub">${money(P.projected.remaining)} 待支出</div></div>
            ${sparkSVG(P.days.slice().reverse(), 'var(--ink)')}
          </div>
          <div class="card-link"><button class="btn sm ghost" data-page="plans">看套餐 →</button></div>
        </div>`)}
    </div>

    ${card('每日支出', '最近 19 天', `
      <div class="card-b">
        ${areaSVG(P.days)}
        <div class="legend" style="margin-top:4px">
          <span><i style="background:var(--accent)"></i>每日支出</span><span class="spacer"></span>
          <span>Avg/day $414.08</span><span>Peak $1,125.65 · 8/31</span><span>昨日 $145.30</span>
        </div>
      </div>`, `<span class="tag plain">Avg/day $414.08</span><span class="tag plain">Peak $1,125.65</span>`)}

    <div class="grid g3 mt16">
      ${card('项目支出 Top 5', '本月',
        `<div class="card-b flush">${D.projects.slice(0,5).map(p => `
          <div class="row" data-act="open-project" data-id="${p.n}">
            <span class="dotc" style="background:${p.color}"></span>
            <div><div>${p.n}</div><div class="sub">${p.team} · 预算 ${money(p.budget)}</div></div>
            <div class="r">${money(p.v)}</div>
            <div class="row-bar">${bar(p.share*2)}</div>
          </div>`).join('')}</div>`)}
      ${card('模型构成', '按成本',
        `<div class="card-b"><div class="mini-rows">${D.models.slice(0,5).map(m => `
          <div>
            <div class="mr-head"><span>${m.n}</span><b class="num">${money(m.v)} · ${m.share}%</b></div>
            ${bar(m.share*2,'thin')}
          </div>`).join('')}</div></div>`)}
      ${card('接入状态', '12 个连接器',
        `<div class="card-b flush">${state.connectors.slice(0,5).map(c => `
          <div class="row" data-act="goto-connectors">
            <span class="ico">${icon('plug',13)}</span>
            <div><div>${c.n}</div><div class="sub">${c.last} · ${c.sync}</div></div>
            <span class="tag ${c.status==='ok'?'ok':c.status==='warn'?'warn':'warn'}">${c.status==='ok'?'已连接':c.status==='warn'?'延迟':'待授权'}</span>
          </div>`).join('')}</div>`)}
    </div>

    <div class="grid g3 mt16">
      ${card('活动', '按任务', `<div class="card-b"><div class="mini-rows">${P.activity.map(a => `
        <div>
          <div class="mr-head"><span>${a.n}</span><b class="num">${money(a.v)}</b></div>
          ${bar(a.share, 'thin')}
        </div>`).join('')}</div></div>`)}
      ${card('Core tools', '调用次数', `<div class="card-b flush">${P.coreTools.map(([n, v]) => `
        <div class="row"><span class="ico">${icon('bolt',13)}</span><div>${n}</div><div class="r num">${v.toLocaleString()}</div></div>`).join('')}</div>`)}
      ${card('Shell commands', '最常用', `<div class="card-b flush">${P.shell.map(([n, v]) => `
        <div class="row"><span class="ico">${icon('bolt',13)}</span><div class="mono" style="font-size:11px">${n}</div><div class="r num">${v}</div></div>`).join('')}</div>`)}
    </div>

    <div class="grid g2 mt16">
      ${card('MCP servers', '调用次数', `<div class="card-b flush">${P.mcp.map(([n, v]) => `
        <div class="row"><span class="ico">${icon('plug',13)}</span><div>${n}</div><div class="r num">${v}</div></div>`).join('')}</div>`)}
      ${card('Skills & Agents', '使用次数', `<div class="card-b flush">${P.skills.map(([n, v]) => `
        <div class="row"><span class="ico">${icon('spark',13)}</span><div>${n}</div><div class="r num">${v}</div></div>`).join('')}</div>`)}
    </div>

    <div class="grid g21 mt16">
      ${card('预算水位', '工作区 · 月度',
        `<div class="card-b">
          <div class="ring-row">
            <div class="ring sm">
              <svg width="92" height="92" viewBox="0 0 92 92">
                <circle cx="46" cy="46" r="39" fill="none" stroke="var(--line-soft)" stroke-width="4"/>
                <circle cx="46" cy="46" r="39" fill="none" stroke="var(--accent)" stroke-width="4" stroke-linecap="round" stroke-dasharray="245" stroke-dashoffset="66"/>
              </svg>
              <div class="ring-txt"><div><b class="num">73%</b><span>OF BUDGET</span></div></div>
            </div>
            <div class="ring-col">
              <div class="kv"><span>已用</span><b>${money(r.spent)}</b></div>
              <div class="kv"><span>剩余</span><b>${money(r.budget-r.spent)}</b></div>
              <div class="kv"><span>预计月底</span><b style="color:var(--red)">${money(r.proj)}</b></div>
            </div>
          </div>
          <div class="hr"></div>
          <div class="btn-row">
            <button class="btn sm" data-act="goto-budgets">调整预算</button>
            <button class="btn sm primary" data-act="goto-reconcile">去对账</button>
          </div>
        </div>`)}
      ${card('需要处理', '按影响排序', `<div class="card-b flush">
        ${D.findings.slice(0,3).map(f => `
          <div class="row" data-act="open-finding" data-id="${f.id}">
            <span class="tag ${f.lvl==='高'?'bad':f.lvl==='中'?'warn':'plain'}">${f.lvl}</span>
            <div><div>${f.t}</div><div class="sub">可节省 ${money(f.v)} / 月</div></div>
            <div class="r acc-ink">${money(f.v)}</div>
          </div>`).join('')}
        <div class="card-foot"><button class="btn sm ghost" data-act="goto-optimize">查看全部 6 条建议</button></div>
      </div>`)}
    </div>`;
};

/* 2. 用量 */
pages.usage = () => {
  const tab = state.usageTab;
  const sets = {
    people: { cols:['成员','项目','角色','Tokens','成本','环比','占比',''],
      rows: D.members },
    projects: { cols:['项目','团队','预算','Tokens','成本','环比','占比',''],
      rows: D.projects.map(p => ({ n:p.n, team:p.team, t:`预算 ${p.budget ? money(p.budget) : '未设'}`, v:p.v, mom:p.mom, tokens: p.tokens || '—', calls:0 })) },
    models: { cols:['模型','供应商','输入/输出价','Tokens','成本','缓存命中','占比',''],
      rows: D.models.map(m => ({ n:m.n, team:m.vendor, t:`$${m.inp} / $${m.out}`, v:m.v, mom:0, tokens:m.tokens, cache:m.cache })) },
    tools: { cols:['工具','类型','调用次数','Tokens','成本','环比','占比',''],
      rows: D.tools.map(t => ({ n:t.n, team:'IDE / CLI', t:t.calls, v:t.v, mom:t.trend, tokens:t.tokens || '—' })) }
  };
  const set = sets[tab];
  const total = set.rows.reduce((s, x) => s + x.v, 0);
  const rows = set.rows.map(x => ({
    cells: [
      { v:`<div class="cell-proj"><span class="person"><span class="avatar-s">${x.n[0]}</span><span class="strong">${x.n}</span></span></div>` },
      { v:`<span class="muted">${x.team}</span>` },
      { v:`<span class="m">${x.t}</span>` },
      { v:`<span class="m">${x.tokens || '—'}</span>`, cls:'r' },
      { v:`<span class="strong num">${money(x.v)}</span>`, cls:'r' },
      { v:x.mom === 0 ? '<span class="muted">—</span>' : `<span class="${x.mom>0?'up':'down'} num">${x.mom>0?'+':''}${x.mom}%</span>`, cls:'r' },
      { v:miniBar(x.v/total*100), cls:'r' },
      { v:`<span class="muted">${(x.v/total*100).toFixed(1)}%</span>`, cls:'r' }
    ],
    draw: tab === 'people' ? 'usage' : (tab === 'projects' ? 'project' : ''), id: x.n
  }));
  return pageHead('用量', '按人 / 项目 / 模型 / 工具拆开，每一分钱都能落到去处', `
      <button class="btn" data-act="export">${icon('down',13)} 导出 CSV</button>
      <button class="btn primary" data-act="new-budget">${icon('plus',13)} 建预算</button>
    `) + `
    ${kpiRow([
      { k:'本期合计', v:money(total), d:'按当前筛选范围累计' },
      { k:'活跃对象', v:set.rows.length, s:' 个', d:'本机采集 · 当前范围有记录的对象' },
      { k:'人均成本', v:D.members.length ? money(Math.round(total/D.members.length)) : '—', d:D.members.length ? '按成员数平摊' : '接入团队服务端后按成员统计' },
      { k:'最高单项', v:set.rows.length ? money(Math.max(...set.rows.map(x=>x.v))) : '—', d:set.rows.length ? set.rows.slice().sort((a,b)=>b.v-a.v)[0].n : '暂无数据' }
    ])}
    <div class="tabs" id="usageTabs">
      <button data-tab="people" class="${tab==='people'?'on':''}">按人</button>
      <button data-tab="projects" class="${tab==='projects'?'on':''}">按项目</button>
      <button data-tab="models" class="${tab==='models'?'on':''}">按模型</button>
      <button data-tab="tools" class="${tab==='tools'?'on':''}">按工具</button>
      <span class="ind"></span>
    </div>
    <div class="filters">
      <label class="input">${icon('filter',13)}<input id="usageQ" placeholder="搜索${set.cols[0]}" value="${state.filters.q}"></label>
      <div class="select">全部团队 ${icon('down',11)}</div>
      <div class="select">全部连接器 ${icon('down',11)}</div>
      <span class="spacer"></span>
      <span class="muted" style="font-size:10.5px">点击行查看明细 · 长按可批量选择</span>
    </div>
    ${card('', '', `<div id="usageTable">${tableHTML(set.cols.map(c => ({n:c})), rows, {click:true})}</div>`,
      `<span class="sub">${set.rows.length} 项 · 合计 ${money(total)}</span>`)}
    <div style="display:flex;justify-content:center;padding:14px"><button class="btn sm" data-act="load-more-usage">加载更多</button></div>
  `;
};

/* 3. 会话 */
pages.sessions = () => {
  const sess = D.sessions;
  const rows = sess.map(s => ({
    cells: [
      { v:`<span class="m">${esc(s.t)}</span>` },
      { v:`<div class="person"><span class="avatar-s">${esc((s.m||'—')[0])}</span>${esc(s.m)}</div>` },
      { v:`<span class="tag plain">${esc(s.tool)}</span>` },
      { v:`<span class="muted">${esc(s.proj)}</span>` },
      { v:`<span class="m">${esc(s.model)}</span>` },
      { v:`<span class="m">${esc(s.inp)} / ${esc(s.out)}</span>`, cls:'r' },
      { v:`<span class="m">${esc(s.cache)}</span>`, cls:'r' },
      { v:`<span class="strong num">${money(s.v)}</span>`, cls:'r' },
      { v:`<span class="m">${s.calls} 次</span>`, cls:'r' },
      { v:s.ok==='ok'?'<span class="tag ok">正常</span>':s.ok==='warn'?'<span class="tag warn">偏长</span>':'<span class="tag bad">低效</span>' }
    ],
    draw:'session', id:esc(s.id)
  }));
  const shown = rows.slice(0, WIN.first);
  state._sessMore = { rest: rows.slice(WIN.first), total: rows.length };
  const bad = sess.filter(s => s.ok !== 'ok').length;
  const worst = sess.length ? sess.reduce((m, s) => (s.v > m.v ? s : m), sess[0]) : null;
  return pageHead('会话', '每条 Agent 会话的用量、成本与效率，不含对话内容', `
      <div class="select">全部工具 ${icon('down',11)}</div>
      <button class="btn" data-act="export">${icon('down',13)} 导出</button>
    `) + `
    ${kpiRow([
      { k:'本期会话', v:D.ranges[state.range].sessions, s:' 条', d:'所选时间窗内的会话总数' },
      { k:'低效会话', v:bad, s:' 条', d:'单条成本超 $8，建议复核', badge:bad?'关注':'健康', badgeCls:bad?'warn':'ok' },
      { k:'一次通过', v:(P.oneShot != null ? Math.round(P.oneShot) : 0) + '%', d:'编辑一次通过（本机口径）' },
      { k:'单会话最高', v:worst ? money(worst.v) : '—', d:worst ? `${esc(worst.model)} · ${worst.calls} 次调用` : '暂无会话数据' }
    ])}
    <div class="filters">
      <label class="input">${icon('filter',13)}<input id="sessQ" placeholder="搜索成员 / 项目 / 会话 ID"></label>
      <div class="select">全部项目 ${icon('down',11)}</div>
      <div class="select">全部模型 ${icon('down',11)}</div>
      <span class="spacer"></span>
      <span class="muted" style="font-size:10.5px">只展示元数据，不包含 prompt 与代码内容</span>
    </div>
    ${card('', '',
      rows.length ? tableHTML(
        ['时间','成员','工具','项目','模型','输入 / 输出','缓存','成本','调用','状态'].map(n=>({n})), shown, {click:true, tbodyId:'sessTbody'})
      : emptyRows(['时间','成员','工具','项目','模型','输入 / 输出','缓存','成本','调用','状态'].map(n=>({n})), '本窗口没有会话记录 — 点右上角刷新或执行 meter scan'),
      `<span class="sub" id="sessMoreNote">显示 ${shown.length} / ${rows.length} 条 · 滚动加载更多</span>`)}
  `;
};

/* 4. PR 与评审 */
pages.prs = () => {
  const rows = D.prs.map(p => ({
    cells: [
      { v:`<span class="mono strong">${esc(p.id)}</span>` },
      { v:`<span class="muted">${esc(p.repo)}</span>` },
      { v:`<span class="strong">${esc(p.t)}</span>` },
      { v:esc(p.m) },
      { v:`<span class="tag plain">${esc(p.ai)}</span>` },
      { v:`<span class="m">${p.calls}</span>`, cls:'r' },
      { v:`<span class="m">${p.cm}</span>`, cls:'r' },
      { v:`<span class="strong num">${money(p.v)}</span>`, cls:'r' },
      { v:p.state==='merged'?'<span class="tag ok">已合并</span>':p.state==='review'?'<span class="tag warn">评审中</span>':'<span class="tag plain">已关闭</span>' }
    ],
    draw:'pr', id:esc(p.id)
  }));
  const y = D.yield || {};
  const mems = y.members || [];
  return pageHead('PR 与评审', '成员上报的成本 vs 产出归因（git 历史在成员本地，服务端只汇总）', `
      <button class="btn" data-act="export">${icon('down',13)} 导出</button>
    `) + `
    ${kpiRow([
      { k:'归因会话', v:y.sessions ?? 0, s:' 条', d:'成员 meter yield 上报的会话数' },
      { k:'归因成本', v:money(y.costUsd || 0), d:'有产出归因的花费' },
      { k:'归因率', v:(y.attributionRate ?? 0) + '%', d:'归因成本 / 团队总成本' },
      { k:'上报成员', v:mems.length, s:' 人', d:mems.length ? 'PR 明细待成员端上报' : '暂无成员上报', badge:mems.length?'已归因':'待上报', badgeCls:mems.length?'ok':'plain' }
    ])}
    <div class="grid g21 mb16">
      ${card('', '',
        rows.length ? tableHTML(['PR','仓库','标题','作者','AI 工具','调用','评论','成本','状态'].map(n=>({n})), rows, {click:true})
        : emptyRows(['PR','仓库','标题','作者','AI 工具','调用','评论','成本','状态'].map(n=>({n})), '成员端 meter yield 上报 PR 明细后显示；当前服务端只有归因汇总'),
        `<span class="sub">本期归因 ${y.sessions ?? 0} 条会话 · ${mems.length} 名成员</span>`)}
      ${card('归因口径', '服务端汇总', `<div class="card-b">
        <div class="kv"><span>归因会话</span><b>${y.sessions ?? 0} 条</b></div>
        <div class="kv"><span>归因成本</span><b>${money(y.costUsd || 0)}</b></div>
        <div class="kv"><span>归因率</span><b>${y.attributionRate ?? 0}%</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.65">PR 级明细由成员本地 <code>meter yield</code> 产出并上报摘要；服务端不读代码仓库，只聚合人数、会话数与金额。</p>
      </div>`)}
    </div>
  `;
};

/* 5. 支出 */
pages.spend = () => {
  const tab = state.spendTab || 'people';
  const src = tab === 'projects' ? D.projects : tab === 'models' ? D.models.map(m=>({n:m.n,v:m.v,share:m.share,budget:0,mom:0})) : D.members;
  const totalV = src.reduce((s, x) => s + (Number(x.v) || 0), 0) || 1;
  const rows = src.map(x => ({
    cells: [
      { v:`<span class="strong">${esc(x.n)}</span>` },
      { v:`<span class="m">${x.mom>0?'+':''}${x.mom||0}%</span>`, cls:'r' },
      { v:`<span class="num">${money(x.v)}</span>`, cls:'r' },
      { v:miniBar(x.share||(x.v/totalV*100)), cls:'r' },
      { v:`<span class="m">${(x.share||(x.v/totalV*100)).toFixed(1)}%</span>`, cls:'r' },
      { v:`<span class="num">${money(x.v)}</span>`, cls:'r' },
      { v:'<span class="muted">接入服务端后分摊</span>', cls:'r' }
    ]
  }));
  const attr = D.usageAttr || { share: 0, unattrUsd: 0 };
  const variance = D.recon ? (D.recon.varianceUSD || 0) : null;
  return pageHead('支出', '按维度分摊账单，给财务一份可对账的明细', `
      <button class="btn" data-act="export-csv">${icon('down',13)} 导出账单</button>
      <button class="btn primary" data-act="goto-reconcile">${icon('check',13)} 去对账</button>
    `) + `
    ${kpiRow([
      { k:'本月账单', v:money(D.ranges[state.range].spent), d:'按服务端计价 · 不含席位费' },
      { k:'已归属', v:Math.round(attr.share) + '%', d:'成员上报归因覆盖的用量', badge:'口径', badgeCls:'plain' },
      { k:'待归属', v:money(attr.unattrUsd), d:'未绑定成员的设备事件' },
      { k:'对账差异', v:variance == null ? '—' : money(Math.abs(variance)), d:D.recon ? '账本 vs 已录账单' : '接入服务端后显示' }
    ])}
    <div class="tabs" id="spendTabs">
      <button data-tab="people" class="${tab==='people'?'on':''}">按人分摊</button>
      <button data-tab="projects" class="${tab==='projects'?'on':''}">按项目分摊</button>
      <button data-tab="models" class="${tab==='models'?'on':''}">按模型分摊</button>
      <span class="ind"></span>
    </div>
    ${src.length ? card('', '', tableHTML(
      ['对象','环比','本月成本','占比','占比值','直接用量','共享成本'].map(n=>({n})), rows, {}),
      `<span class="sub">共享成本按活跃天数分摊 · 点击导出给财务</span>`) : card('', '', tab === 'people'
      ? linkEmpty('接入后这里按成员分摊账单')
      : emptyRows(['对象','环比','本月成本','占比','占比值','直接用量','共享成本'].map(n=>({n})), '当前筛选范围内没有记录'))}
    <div class="grid g2 mt16">
      ${card('分摊口径', '', `<div class="card-b">
        <div class="kv"><span>直接用量</span><b>对象自身事件成本</b></div>
        <div class="kv"><span>共享成本</span><b>接入服务端后按活跃天数加权分摊</b></div>
        <div class="kv"><span>计价口径</span><b>服务端计价 · 不含席位费</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.6">共享成本按成员在项目中的活跃天数加权分摊；缓存命中按实际计费价计算，不重复分摊。</p>
      </div>`)}
      ${card('账单来源', '来自月度对账', `<div class="card-b flush">
        ${D.recon && (D.recon.providers||[]).length ? (D.recon.providers||[]).map(p=>`
          <div class="row"><span class="ico">${icon('wallet',13)}</span><div><div>${esc(p.name)}</div><div class="sub">账本 ${money(p.ledgerUsd||0)} · ${p.flag==='missing-invoice'?'账单未录入':'已录账单'}</div></div><div class="r">${p.invoiceUsd ? money(p.invoiceUsd) : '—'}</div></div>`).join('')
        : '<div class="row"><div class="sub">暂无供应商账单数据</div></div>'}
      </div>`)}
    </div>
  `;
};

/* 6. 模型 */
pages.models = () => {
  return pageHead('模型', '各模型的单价、用量、缓存命中与替换建议', `
      <button class="btn" data-act="export">${icon('down',13)} 导出</button>
    `) + `
    ${kpiRow([
      { k:'模型数', v:D.models.length, s:' 个', d:'来自本窗口真实事件' },
      { k:'最贵模型', v:D.models.length ? esc(D.models[0].n) : '—', d:D.models.length ? ('本月 ' + money(D.models[0].v) + ' · 占 ' + D.models[0].share + '%') : '暂无数据' },
      { k:'缓存命中', v:(D.ranges[state.range].cache || 0) + '%', d:'整体缓存命中率' },
      { k:'单模型最高占比', v:D.models.length ? Math.max(...D.models.map(m=>m.share||0)).toFixed(1) + '%' : '—', d:'超过 40% 建议评估替代', badge:'集中度', badgeCls:'plain' }
    ])}
    ${card('', '', `<div class="tbl-wrap"><table class="tbl">
      <thead><tr><th>模型</th><th>供应商</th><th class="r">输入价</th><th class="r">输出价</th><th class="r">Tokens</th><th class="r">缓存命中</th><th class="r">一次通过</th><th class="r">本月成本</th><th class="r">占比</th><th>建议</th><th></th></tr></thead>
      <tbody>${D.models.map((m,i)=>`<tr class="click" data-act="open-model" data-id="${i}">
        <td><span class="strong">${m.n}</span></td>
        <td><span class="muted">${m.vendor}</span></td>
        <td class="r"><span class="m">$${m.inp}</span></td>
        <td class="r"><span class="m">$${m.out}</span></td>
        <td class="r"><span class="m">${m.tokens}</span></td>
        <td class="r"><span class="m">${m.cache}%</span></td>
        <td class="r"><span class="m">${m.oneShot}%</span></td>
        <td class="r"><span class="strong num">${money(m.v)}</span></td>
        <td class="r">${miniBar(m.share*100)}</td>
        <td><span class="tag ${m.fit==='偏贵'?'warn':m.fit==='推荐'?'ok':'plain'}">${m.fit}</span></td>
        <td class="r"><span class="muted">${icon('right',12)}</span></td>
      </tr>`).join('')}</tbody></table></div>`)}
    <div class="grid g3 mt16">
      ${card('替代评估入口', '按真实成本排序', `<div class="card-b flush">
        ${D.models.length ? D.models.slice(0, 3).map(m=>`
          <div class="row"><span class="ico">${icon('bolt',13)}</span><div><div>${esc(m.n)} · 占 ${m.share}%</div><div class="sub">运行 meter compare ${esc(m.n)} &lt;候选模型&gt; 评估替代</div></div><div class="r" style="color:#2B8A3E">${money(m.v)}</div></div>`).join('')
        : '<div class="row"><div class="sub">暂无模型数据</div></div>'}
      </div>`)}
      ${card('缓存表现', '本月', `<div class="card-b">
        <div style="font-size:28px;font-weight:500;letter-spacing:-.03em">${D.ranges[state.range].cache || 0}%</div>
        <div class="muted" style="font-size:10.5px;margin-top:3px">整体缓存命中率</div>
        <div class="hr"></div>
        <div class="kv"><span>模型数</span><b>${D.models.length}</b></div>
        <div class="kv"><span>最高单价</span><b>${D.models.length ? "$" + Math.max(...D.models.map(m=>(Number(m.inp)||0)+(Number(m.out)||0))) + " / M" : "—"}</b></div>
      </div>`)}
      ${card('单价对照', '每百万 token', `<div class="card-b">
        ${[['Opus 4.5',15,75],['Sonnet 4.5',3,15],['GPT-5.1',2.5,10],['DeepSeek V4',0.27,1.1]].map(x=>`
          <div style="display:flex;justify-content:space-between;font-size:11px;padding:7px 0;border-bottom:1px solid #F0F0F0"><span>${x[0]}</span><span class="m">$${x[1]} / $${x[2]}</span></div>`).join('')}
      </div>`)}
    </div>`;
};

/* 7. 优化建议 */
pages.optimize = () => {
  const items = D.findings;
  return pageHead('优化建议', '可执行的省钱动作，按影响排序', `
      <button class="btn" data-act="rescan">${icon('refresh',13)} 重新扫描</button>
      <button class="btn" data-act="export">${icon('down',13)} 导出建议</button>
    `) + `
    ${kpiRow([
      { k:'潜在节省', v:money(1458), s:'/ 月', d:'按当前用量估算', badge:'可执行', badgeCls:'acc' },
      { k:'发现', v:6, s:' 条', d:'2 条高影响 · 3 条中 · 1 条低' },
      { k:'已处理', v:state.resolved.size, s:' 条', d:'本月累计处理 4 条' },
      { k:'健康分', v:'62', s:'/100', d:'较上月 +7', badge:'改善', badgeCls:'ok' }
    ])}
    <div class="filters">
      <div class="select">全部影响 ${icon('down',11)}</div>
      <div class="select">全部类别 ${icon('down',11)}</div>
      <span class="spacer"></span>
      <span class="muted" style="font-size:10.5px">共 ${items.length} 条 · 预计每月节省 ${money(1458)}</span>
    </div>
    <div class="card">
      ${items.map(f => {
        const done = state.resolved.has(f.id);
        return `<div style="border-bottom:1px solid #F0F0F0" data-finding="${f.id}">
          <div class="row" data-act="toggle-finding" data-id="${f.id}" style="${done?'opacity:.55':''}">
            <span class="tag ${f.lvl==='高'?'bad':f.lvl==='中'?'warn':'plain'}">${f.lvl}</span>
            <div style="flex:1"><div class="strong">${f.t} ${done?'<span class="tag ok">已处理</span>':''}</div><div class="sub">${f.desc}</div></div>
            <div class="r" style="color:#E8590C;min-width:64px;text-align:right">${money(f.v)}<div class="sub" style="color:#A1A1AA">/ 月</div></div>
            <span class="muted" style="transform:rotate(90deg)">${icon('right',13)}</span>
          </div>
          <div class="finding-detail" style="display:none;padding:0 14px 14px 44px">
            <div class="mono-block"><code>${f.cmd}</code><button class="copybtn press" data-act="copy" data-id="${f.cmd}">复制</button></div>
            <div style="display:flex;gap:8px;margin-top:10px">
              <button class="btn sm primary" data-act="resolve" data-id="${f.id}">标记已处理</button>
              <button class="btn sm" data-act="assign" data-id="${f.id}">指派给负责人</button>
              <span class="muted" style="font-size:10.5px;margin-left:auto;align-self:center">预计影响 ${f.tokens} tokens · ${money(f.v)}</span>
            </div>
          </div>
        </div>`;
      }).join('')}
    </div>`;
};

/* 8. 预算告警 */
pages.budgets = () => {
  const team = D.teamBudgets || [];
  const local = state.budgets || [];
  const all = team.concat(local);
  const monthly = team.filter(b => b.period === '月度');
  const total = monthly.reduce((s, b) => s + (b.total || 0), 0);
  const ledger = D.recon ? (D.recon.ledgerCashUSD || 0) : 0;
  const used = total && ledger ? Math.min(ledger, total) : ledger;
  const alerts = D.teamAlerts || [];
  const badN = alerts.filter(a => a.severity === 'critical').length;
  const warnN = alerts.filter(a => a.severity === 'warning').length;
  const blockN = team.filter(b => b.block).length;
  return pageHead('预算告警', '服务端五层预算（团队/项目/成员/工具/全局）与实时告警', `
      <button class="btn" data-act="new-budget">${icon('plus',13)} 新建预算</button>
      <button class="btn primary" data-act="goto-policies">${icon('shield',13)} 告警策略</button>
    `) + `
    ${kpiRow([
      { k:'团队月度预算', v: total ? money(total) : '—', s: total ? '' : '', d: monthly.length ? `${monthly.length} 条月度预算（服务端）` : '服务端未配置月度预算' },
      { k:'已使用', v: money(ledger), s: total ? `/ ${money(total)}` : '', d: total ? `整体使用率 ${(ledger/total*100).toFixed(1)}%（账本口径）` : '本月账本支出' },
      { k:'告警中', v: alerts.length, s:' 条', d:`${badN} 条严重 · ${warnN} 条预警`, badge:alerts.length?'需处理':'正常', badgeCls:alerts.length?'bad':'ok' },
      { k:'阻断保护', v:blockN, s:' 条', d:'超限后 guard 本地真阻断（断网可用）', badge:blockN?'已启用':'未启用', badgeCls:blockN?'acc':'plain' }
    ])}
    ${all.length ? card('', '', tableHTML(
      ['预算对象','范围','周期','预算','已用','使用率','阈值','状态','负责人',''].map(n=>({n})),
      all.map(b => ({
        cells:[
          { v:`<span class="strong">${esc(b.n)}</span>` },
          { v:`<span class="muted">${esc(b.scope)}</span>` },
          { v:`<span class="tag plain">${esc(b.period)}</span>` },
          { v:`<span class="num">${money(b.total||0)}</span>`, cls:'r' },
          { v:b.used == null ? '<span class="muted">—</span>' : `<span class="num">${money(b.used)}</span>`, cls:'r' },
          { v:(b.used != null && b.total) ? `<div style="display:flex;align-items:center;gap:8px;justify-content:flex-end">${miniBar(b.used/b.total*100, b.st==='risk'?'red':b.st==='warn'?'':'green')}<span class="m">${(b.used/b.total*100).toFixed(0)}%</span></div>` : '<span class="muted">—</span>', cls:'r' },
          { v:`<span class="m">${esc(b.th)}</span>`, cls:'r' },
          { v:statusTag(b.st||'ok') },
          { v:`<span class="muted">${esc(b.owner||'—')}</span>` },
          { v:`<button class="btn sm" data-act="edit-budget" data-id="${esc(b.n)}">调整</button>` }
        ]
      })), {}) ) : card('', '', linkEmpty('在服务端执行 meter budgets（POST /api/v1/budgets）或本地 meter budget add 后显示'))}
    <div class="grid g2 mt16">
      ${card('告警规则', '服务端每 5 分钟评估一轮', `<div class="card-b flush">
        ${(D.alertRules||[]).length ? D.alertRules.map(r=>`
          <div class="row"><span class="tag ${r.enabled?'ok':'plain'}">${r.enabled?'开':'关'}</span><div><div>${esc(r.name || r.metric)}</div><div class="sub">${esc(r.metric)} ${r.op==='lte'?'≤':'≥'} ${r.value} · ${esc((r.channels||[]).join('/') || 'console')} · 冷却 ${r.cooldownMinutes || 0} 分钟</div></div><div class="r muted">${icon('right',12)}</div></div>`).join('')
        : '<div class="row"><div class="sub">暂无告警规则（服务端内置默认规则会随 bundle 下发）</div></div>'}
      </div>`)}
      ${card('最近告警', '冷却去重后的事件流', `<div class="card-b flush">
        ${alerts.length ? alerts.map(a=>`
          <div class="row"><span class="tag ${a.severity==='critical'?'bad':'warn'}">${a.severity==='critical'?'严重':'预警'}</span><div><div>${esc(a.message || (a.metric + ' ' + a.value))}</div><div class="sub">${fmtT(a.lastAt)} · ${esc(a.ruleName || a.ruleId || '')}</div></div></div>`).join('')
        : '<div class="row"><div class="sub">暂无告警事件</div></div>'}
      </div>`)}
    </div>`;
};

/* 9. 月度对账 */
pages.reconcile = () => {
  const rc = D.recon;
  if (!rc) {
    return pageHead('月度对账', '账本 vs 供应商账单，差异 >5% 自动告警', `
        <button class="btn" data-act="export-csv">${icon('down',13)} 导出对账表</button>
      `) + linkEmpty('接入团队服务端并录入账单（POST /api/v1/invoices 或 /invoices/csv）后，这里显示真实对账结果');
  }
  const provs = rc.providers || [];
  const rows = provs.map(p => {
    const flag = p.flag || 'ok';
    const invoiced = p.invoiceUsd != null && p.invoiceUsd > 0;
    const overVar = Math.abs(p.variancePct || 0) > 5;
    return {
      cells: [
        { v:`<span class="strong">${esc(p.name)}</span>` },
        { v:`<span class="m">${esc(rc.period || '')}</span>` },
        { v:`<span class="num">${money(p.ledgerUsd || 0)}</span>`, cls:'r' },
        { v:invoiced ? `<span class="num">${money(p.invoiceUsd)}</span>` : '<span class="muted">未录入</span>', cls:'r' },
        { v:`<span class="num" style="color:${(p.variance||0) > 0 ? '#C92A2A' : '#2B8A3E'}">${(p.variance||0) > 0 ? '+' : '-'}${money(Math.abs(p.variance || 0))}</span>`, cls:'r' },
        { v:`<span class="m">${(p.variancePct || 0).toFixed(1)}%</span>`, cls:'r' },
        { v:flag === 'missing-invoice' ? '<span class="tag warn">待录账单</span>'
            : flag === 'missing-ledger' ? '<span class="tag plain">无账本</span>'
            : overVar ? '<span class="tag bad">差异告警</span>'
            : '<span class="tag ok">已核对</span>' },
        { v:flag === 'missing-invoice' ? '<span class="muted">POST /api/v1/invoices</span>' : '<span class="muted">—</span>', cls:'r' }
      ]
    };
  });
  const invoicedN = provs.filter(p => p.invoiceUsd != null && p.invoiceUsd > 0).length;
  const overN = provs.filter(p => Math.abs(p.variancePct || 0) > 5).length;
  return pageHead('月度对账', '账本 vs 供应商账单，差异 >5% 自动告警', `
      <button class="btn" data-act="export-csv">${icon('down',13)} 导出对账表</button>
      <button class="btn primary" data-act="recon-all">${icon('check',13)} 全部确认</button>
    `) + `
    ${kpiRow([
      { k:'账本合计', v:money(rc.ledgerCashUSD || 0), d:`${esc(rc.period || '')} · 服务端计价口径` },
      { k:'账单合计', v:money(rc.invoicesUSD || 0), d:invoicedN ? `${invoicedN}/${provs.length} 个供应商已录账单` : '尚未录入任何账单' },
      { k:'差异', v:money(Math.abs(rc.varianceUSD || 0)), d:overN ? `<span class="bad">${overN} 个供应商差异超 5%</span>` : '<span class="up">均在 5% 阈值内</span>' },
      { k:'未计价', v:money(rc.unpricedUSD || 0), d:rc.includedUSD ? `订阅已覆盖 ${money(rc.includedUSD)}` : '订阅覆盖 $0', badge:(rc.unpricedUSD||0) > 0 ? '关注' : '正常', badgeCls:(rc.unpricedUSD||0) > 0 ? 'warn' : 'ok' }
    ])}
    ${provs.length ? card('', '', tableHTML(
      ['供应商','周期','账本','账单','差异','差异率','状态','操作'].map(n=>({n, cls:n==='账本'||n==='账单'||n==='差异'||n==='差异率'?'r':''})), rows, {}),
      `<span class="sub">口径：服务端按价目表重算 · 客户端自报成本仅作对账列</span>`)
    : card('', '', emptyRows(
      ['供应商','周期','账本','账单','差异','差异率','状态','操作'].map(n=>({n, cls:n==='账本'||n==='账单'||n==='差异'||n==='差异率'?'r':''})),
      '本期还没有供应商账本记录'))}
    <div class="grid g2 mt16">
      ${card('差异说明', '需要财务知悉', `<div class="card-b">
        <div class="kv"><span>账本（服务端计价）</span><b>${money(rc.ledgerCashUSD || 0)}</b></div>
        <div class="kv"><span>已录账单</span><b>${money(rc.invoicesUSD || 0)}</b></div>
        <div class="kv"><span>净差异</span><b>${money(rc.varianceUSD || 0)}</b></div>
        <div class="kv"><span>订阅覆盖</span><b>${money(rc.includedUSD || 0)}</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.65">差异 >5% 的供应商会触发告警并可下钻到模型定位。对账以供应商账单为准；账本口径用于内部成本核算与预算执行。</p>
      </div>`)}
      ${card('对账流程', '', `<div class="card-b flush">
        ${[['1','生成账目','事件落库即按价目表计价（priceVersion 可回溯）',true],['2','录入账单','API / CSV 导入供应商账单',true],['3','差异核对','差异 >5% 自动告警，定位到模型',false]].map(x=>`
          <div class="row"><span class="tag ${x[3]?'ok':'plain'}">${x[1]}</span><div><div class="sub">${x[2]}</div></div><span class="muted mono">${x[0]}</span></div>`).join('')}
      </div>`)}
    </div>`;
};

/* 10. 策略 */
pages.policies = () => {
  if (!D.teamLink.ok) {
    return pageHead('策略', 'Ed25519 签名下发，客户端五项校验', `
        <button class="btn" data-act="new-policy">${icon('plus',13)} 新建策略</button>
      `) + linkEmpty('服务端签名策略（meter team policy push）下发后，这里显示真实规则');
  }
  const meta = D.policyMeta || {};
  const rules = state.policies || [];
  const on = rules.filter(p=>p.on).length;
  return pageHead('策略', 'Ed25519 签名下发，客户端五项校验', `
      <button class="btn" data-act="new-policy">${icon('plus',13)} 新建策略</button>
      <button class="btn" data-act="export">${icon('down',13)} 导出</button>
    `) + `
    ${kpiRow([
      { k:'策略数', v:rules.length, s:' 条', d:`${on} 条已启用` },
      { k:'策略版本', v:'v' + (meta.version || 1), d:'单调递增 · 客户端拒绝降级' },
      { k:'签名', v:'Ed25519', d:meta.keyId ? `密钥 ${esc(String(meta.keyId))} · TOFU 首次信任` : '服务端签名', badge:'签名下发', badgeCls:'acc' },
      { k:'生效期', v: meta.notAfter ? fmtT(meta.notAfter) : '—', d: meta.notBefore ? `自 ${fmtT(meta.notBefore)} 起生效` : '含 NotBefore / NotAfter 防重放' }
    ])}
    ${rules.length ? card('', '', `<div class="card-b flush" id="policyList">
      ${rules.map((p,i)=>`
        <div class="row" style="align-items:flex-start;padding:14px">
          <div style="flex:1;min-width:0">
            <div style="display:flex;align-items:center;gap:8px"><span class="strong">${esc(p.n)}</span><span class="tag ${p.on?'ok':'plain'}">${p.on?'生效中':'已停用'}</span></div>
            <div class="sub" style="line-height:1.55;max-width:720px">${esc(p.d)}</div>
            <div style="display:flex;gap:14px;margin-top:6px;font-size:10px;color:#A1A1AA">
              <span>动作 ${esc(p.action || '—')}</span><span>匹配 ${esc(p.value || '—')}</span><span>更新 ${p.updated ? fmtT(p.updated) : '—'}</span>
            </div>
          </div>
          <span class="tag acc">签名下发</span>
        </div>`).join('')}
    </div>`) : card('', '', linkEmpty('服务端还没有任何策略规则'))}
    <div class="grid g2 mt16">
      ${card('客户端五项校验', '策略要全部通过才会写入本地', `<div class="card-b">
        <div class="kv"><span>签名验证</span><b>Ed25519 · TOFU</b></div>
        <div class="kv"><span>团队匹配</span><b>teamId 绑定</b></div>
        <div class="kv"><span>版本不回退</span><b>拒绝降级</b></div>
        <div class="kv"><span>NotBefore</span><b>未生效拒写</b></div>
        <div class="kv"><span>NotAfter</span><b>过期拒写</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.65">策略由服务端私钥签名，成员本地只验不签；任何被篡改的策略会在验签处被拒绝。${meta.note ? '备注：' + esc(String(meta.note)) : ''}</p>
      </div>`)}
      ${card('与预算的联动', 'budgetsHash', `<div class="card-b">
        <div class="kv"><span>预算快照哈希</span><b class="mono" style="font-size:11px">${esc(String(meta.budgetsHash || '—')).slice(0, 20)}</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.65">策略文档携带签发时的预算快照哈希；预算在客户端经 guard pack 本地执行——超限由 guard 真阻断，断网可用（72h 宽限）。</p>
      </div>`)}
    </div>`;
};

/* 11. 审计 */
pages.audit = () => {
  if (!D.teamLink.ok) {
    return pageHead('审计日志', '谁在什么时候改了什么，全部留痕', `
        <button class="btn" data-act="export-csv">${icon('down',13)} 导出</button>
      `) + linkEmpty('接入团队服务端（admin / write:finance）后，这里显示真实哈希链审计日志');
  }
  const today = new Date();
  const todayKey = String(today.getMonth()+1).padStart(2,'0') + '/' + String(today.getDate()).padStart(2,'0');
  const todayN = D.audits.filter(a => (a.t || '').startsWith(todayKey)).length;
  const verified = D.auditVerified;
  const human = D.audits.filter(a => !/^系统/.test(a.who)).length;
  return pageHead('审计日志', '谁在什么时候改了什么，全部留痕', `
      <button class="btn" data-act="audit-verify">${icon('shield',13)} 校验哈希链</button>
      <button class="btn" data-act="export-csv">${icon('down',13)} 导出</button>
    `) + `
    ${kpiRow([
      { k:'累计操作', v:D.auditSeq || D.audits.length, s:' 条', d:'JSONL 哈希链全量落盘' },
      { k:'今日操作', v:todayN, s:' 条', d:'含系统自动操作' },
      { k:'人工变更', v:human, s:' 条', d:'预算、策略、成员、账单' },
      { k:'链完整性', v: verified == null ? '—' : (verified ? '通过' : '断链'), d: verified == null ? '点「校验哈希链」验证' : (verified ? '最近 20000 条内存尾窗校验一致' : '发现篡改断点，立即排查'), badge: verified == null ? '' : (verified ? '可信' : '危险'), badgeCls: verified == null ? 'plain' : (verified ? 'ok' : 'bad') }
    ])}
    <div class="filters">
      <label class="input">${icon('filter',13)}<input id="auditQ" placeholder="搜索操作者 / 对象"></label>
      <div class="select">全部操作者 ${icon('down',11)}</div>
      <div class="select">最近 7 天 ${icon('down',11)}</div>
      <span class="spacer"></span>
      <span class="muted" style="font-size:10.5px">日志不可编辑、不可删除 · 改历史任何一条都会让链断</span>
    </div>
    ${card('', '',
      D.audits.length ? tableHTML(
        ['时间','操作者','动作','对象','结果','来源'].map(n=>({n})),
        D.audits.map(a => ({ cells:[
          { v:`<span class="m">${esc(a.t)}</span>` },
          { v:`<div class="person"><span class="avatar-s">${esc((a.who||'—')[0])}</span>${esc(a.who)}</div>` },
          { v:`<span class="strong">${esc(a.act)}</span>` },
          { v:`<span class="muted">${esc(a.obj)}</span>` },
          { v:a.res==='success'?'<span class="tag ok">成功</span>':(a.res==='denied'||a.res==='fail'||a.res==='error')?'<span class="tag bad">'+esc(a.res)+'</span>':'<span class="tag warn">'+esc(a.res)+'</span>' },
          { v:`<span class="m">${esc(a.ip)}</span>` }
        ]})))
      : emptyRows(['时间','操作者','动作','对象','结果','来源'].map(n=>({n})), '还没有审计记录'))}
    <div class="empty-state" style="padding:16px"><span>显示最近 ${D.audits.length} 条 · 累计 ${D.auditSeq || D.audits.length} 条 · 完整日志在服务端 audit.jsonl</span></div>`;
};

/* 12. 成员与权限 */
pages.team = () => {
  if (!D.teamLink.ok) {
    return pageHead('成员与权限', '席位、角色、日限额与用量', `
        <button class="btn" data-act="invite">${icon('plus',13)} 邀请成员</button>
      `) + linkEmpty();
  }
  const seats = D.team.seats || 0;
  const activeSeats = D.team.activeSeats || 0;
  const maxCost = Math.max(1, ...D.members.map(m => m.v || 0));
  const rows = D.members.map(m => {
    const role = m.role === 'admin' ? '管理员' : m.role === 'finance' ? '财务' : '成员';
    const stateTag = m.budgetPct >= 100 ? '<span class="tag bad">超限</span>'
      : m.budgetPct >= 80 ? '<span class="tag warn">接近日限额</span>'
      : m.active ? '<span class="tag ok">正常</span>' : '<span class="tag plain">已停用</span>';
    return {
      cells: [
        { v:`<div class="person"><span class="avatar-s">${esc((m.n||'?')[0])}</span><span class="strong">${esc(m.n)}</span></div>` },
        { v:`<span class="tag ${role==='管理员'?'acc':role==='财务'?'blue':'plain'}">${role}</span>` },
        { v:`<span class="muted">${esc(m.r || '—')}</span>` },
        { v:m.dailyLimit ? `<span class="m">$${m.dailyLimit} / 日</span>` : '<span class="muted">—</span>', cls:'r' },
        { v:`<span class="num">${money(m.v || 0)}</span>`, cls:'r' },
        { v:miniBar((m.v || 0) / maxCost * 100), cls:'r' },
        { v:stateTag },
        { v:`<span class="muted" style="font-size:11px">详情</span>`, cls:'r' }
      ],
      draw:'member', id:esc(m.n)
    };
  });
  const actives = D.members.filter(m => (m.calls || 0) > 0).length;
  const totalCost = D.members.reduce((s, m) => s + (m.v || 0), 0);
  const perHead = actives ? Math.round(totalCost / actives) : 0;
  const overN = D.members.filter(m => m.budgetPct >= 80).length;
  const plan = esc(String(D.team.plan || 'Team'));
  return pageHead('成员与权限', '席位、角色、日限额与用量', `
      <button class="btn" data-act="invite">${icon('plus',13)} 邀请成员</button>
      <button class="btn" data-act="export">${icon('down',13)} 导出</button>
    `) + `
    ${kpiRow([
      { k:'席位', v:`${activeSeats} / ${seats}`, d:`还可邀请 ${Math.max(0, seats - activeSeats)} 人 · $${D.team.pricePerSeat || 6} / 席` },
      { k:'活跃成员', v:actives, s:' 人', d:'近 30 天有调用的成员' },
      { k:'人均成本', v:money(perHead), d:'本月 · 按活跃成员分摊' },
      { k:'接近/超限', v:overN, s:' 人', d:'成员级预算 ≥80%', badge:overN?'关注':'正常', badgeCls:overN?'warn':'ok' }
    ])}
    <div class="filters" style="justify-content:space-between">
      <span class="muted" style="font-size:10.5px">${seats} 个席位 · ${plan} 套餐 · 本月账本 ${money(D.recon ? (D.recon.ledgerCashUSD||0) : 0)}</span>
      <span class="tag ${D.team.sso ? 'ok' : 'plain'}">${D.team.sso ? 'SSO 已连接' : 'SSO 未启用'}</span>
    </div>
    ${D.members.length ? card('', '', tableHTML(['成员','角色','项目','日限额','本月','用量','状态',''].map(n=>({n, cls:['日限额','本月','用量'].includes(n)?'r':''})), rows, {click:true}),
      `<span class="sub">${seats} 个席位 · ${plan} 套餐 · 事件按 member_id 归因，多台设备合并到人</span>`)
    : card('', '', emptyRows(['成员','角色','项目','日限额','本月','用量','状态',''].map(n=>({n})), '还没有成员 — 在服务端创建用户或发起 enroll code'))}
    <div class="grid g2 mt16">
      ${card('角色权限', '', `<div class="card-b">
        <div class="kv"><span>管理员</span><b>预算 · 策略 · 成员 · 审计</b></div>
        <div class="kv"><span>财务</span><b>账单 · 对账 · 报表只读</b></div>
        <div class="kv"><span>成员</span><b>只看自己的行级数据</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.65">成员的行级过滤在服务端按 member_id 执行，不是前端隐藏；finance 角色拿不到会话明细。</p>
      </div>`)}
      ${card('成员告警', '预算与失联', `<div class="card-b flush">
        ${(D.teamAlerts||[]).filter(a => a.scope === 'member').length ? (D.teamAlerts||[]).filter(a => a.scope === 'member').map(a=>`
          <div class="row"><span class="tag ${a.severity==='critical'?'bad':'warn'}">${a.severity==='critical'?'超限':'预警'}</span><div><div>${esc(a.message || a.subject)}</div><div class="sub">${fmtT(a.lastAt)}</div></div></div>`).join('')
        : D.members.filter(m => m.budgetPct >= 80).length ? D.members.filter(m => m.budgetPct >= 80).map(m=>`
          <div class="row"><span class="tag warn">接近</span><div><div>${esc(m.n)} · 本月 ${money(m.v)} / 限额 $${m.dailyLimit}</div><div class="sub">预算使用率 ${Math.round(m.budgetPct)}%</div></div></div>`).join('')
        : '<div class="row"><div class="sub">暂无成员级告警</div></div>'}
      </div>`)}
    </div>`;
};

/* 13. 数据接入 */
pages.connectors = () => {
  const ok = state.connectors.filter(c=>c.status==='ok').length;
  const warn = state.connectors.filter(c=>c.status==='warn').length;
  const idle = state.connectors.filter(c=>c.status==='idle').length;
  return pageHead('数据接入', '把各个 Agent 和账单接进来，是数据的第一入口', `
      <button class="btn" data-act="sync-all">${icon('refresh',13)} 全部同步</button>
      <button class="btn primary" data-act="add-connector">${icon('plus',13)} 添加连接器</button>
    `) + `
    ${kpiRow([
      { k:'连接器', v:state.connectors.length, s:' 个', d:'覆盖 Agent / IDE / 账单' },
      { k:'正常', v:ok, s:' 个', d:'数据延迟 < 1 分钟', badge:'健康', badgeCls:'ok' },
      { k:'延迟', v:warn, s:' 个', d:'Azure 凭证 30 天后过期', badge:'检查', badgeCls:'warn' },
      { k:'待授权', v:idle, s:' 个', d:'LiteLLM Gateway 未连接', badge:'待办', badgeCls:'bad' }
    ])}

    <div class="grid g21 mb16">
      <div>
        <div class="filters" style="margin-bottom:10px">
          <div class="select">全部类型 ${icon('down',11)}</div>
          <div class="select">全部状态 ${icon('down',11)}</div>
          <span class="spacer"></span>
          <span class="muted" style="font-size:10.5px">点击卡片查看接入详情</span>
        </div>
        <div class="conn-grid">
          ${state.connectors.map(c => `
            <div class="conn" data-act="open-connector" data-id="${c.id}">
              <div class="h">
                <span class="logo" style="color:${c.status==='ok'?'#111':c.status==='warn'?'#B7791F':'#A1A1AA'}">${c.n[0]}</span>
                <div style="min-width:0">
                  <div class="nm">${c.n}</div>
                  <div class="meta">${c.type}</div>
                </div>
                <span style="margin-left:auto">${c.status==='ok'?'<span class="tag ok">已连接</span>':c.status==='warn'?'<span class="tag warn">延迟</span>':'<span class="tag plain">待授权</span>'}</span>
              </div>
              <div class="kv-mini">
                <div>今日 tokens<b>${c.today ? (c.today/1000).toFixed(0)+'K' : '—'}</b></div>
                <div>今日成本<b>${c.v ? money((c.v/30).toFixed(1)) : '—'}</b></div>
              </div>
              <div class="ft">
                <span class="muted" style="font-size:10px">${c.last} · ${c.sync}</span>
                <span class="muted">${icon('right',12)}</span>
              </div>
            </div>`).join('')}
          <button class="conn press" data-act="add-connector" style="border-style:dashed;align-items:center;justify-content:center;min-height:132px;color:#71717A">
            <span style="width:30px;height:30px;border-radius:50%;border:1px solid #D4D4D4;display:grid;place-items:center">${icon('plus',15)}</span>
            <span style="font-size:12px">添加连接器</span>
            <span style="font-size:10px;color:#A1A1AA">Agent / IDE / API 账单</span>
          </button>
        </div>
      </div>

      ${card('采集原则', '为什么可以放心接',
        `<div class="card-b">
          <div style="display:flex;gap:9px;margin-bottom:12px"><span class="tag ok">只读</span><span class="muted" style="font-size:11px;line-height:1.5">不写入任何工具配置，不修改代码</span></div>
          <div style="display:flex;gap:9px;margin-bottom:12px"><span class="tag ok">元数据</span><span class="muted" style="font-size:11px;line-height:1.5">只取 token、模型、项目、时间，不读取会话内容</span></div>
          <div style="display:flex;gap:9px;margin-bottom:12px"><span class="tag ok">本地优先</span><span class="muted" style="font-size:11px;line-height:1.5">本地 Agent 数据先在设备内聚合，再上传汇总值</span></div>
          <div style="display:flex;gap:9px"><span class="tag ok">可删除</span><span class="muted" style="font-size:11px;line-height:1.5">断开连接器即停止采集，历史数据 7 天内清除</span></div>
          <div class="hr"></div>
          <div class="kv"><span>今日上报</span><b>412 KB</b></div>
          <div class="kv"><span>平均延迟</span><b>38 秒</b></div>
          <div class="kv"><span>失败重试</span><b>3 次</b></div>
        </div>`)}
    </div>

    ${card('同步日志', '最近 8 条', `<div class="card-b flush">
      ${[['14:06','Anthropic API','拉取账单','成功 · 1,284 条'],['14:05','Claude Code','增量上报','成功 · 86 条'],['13:42','Azure OpenAI','拉取用量','失败 · 凭证即将过期'],['13:20','Cursor','增量上报','成功 · 42 条']].map(x=>`
        <div class="row"><span class="m">${x[0]}</span><span class="ico">${icon('plug',13)}</span><div><div>${x[1]}</div><div class="sub">${x[2]}</div></div><div class="r" style="font-size:11px;color:${x[3].includes('失败')?'#B7791F':'#2B8A3E'}">${x[3]}</div></div>`).join('')}
    </div>`, `<button class="btn sm ghost" data-act="export">查看全部</button>`)}`;
};

/* 14. 套餐 */
pages.plans = () => {
  return pageHead('套餐与额度', '席位、功能与账单', `
      <button class="btn" data-act="export-csv">${icon('down',13)} 下载发票</button>
    `) + `
    ${kpiRow([
      { k:'当前套餐', v:'Team', d:'12 / 20 席位 · 月度订阅' },
      { k:'本月费用', v:money(72), d:'$6 / 人 × 12 人' },
      { k:'数据保留', v:'13 个月', d:'超出部分可归档' },
      { k:'下次账单', v:'12/01', d:'预计 $72 · 未含超额用量', badge:'自动续费', badgeCls:'ok' }
    ])}
    <div class="grid g2 mb16">
      ${card('5 小时窗口', '已用 7%', `<div class="card-b">
        <div style="font-size:30px;font-weight:600;letter-spacing:-.04em">7%</div>
        ${bar(7,'thin','green')}
        <div class="muted" style="font-size:11px;margin-top:8px">2h 43m 后重置</div>
      </div>`)}
      ${card('周额度', '已用 94%', `<div class="card-b">
        <div style="font-size:30px;font-weight:600;letter-spacing:-.04em;color:var(--accent)">94%</div>
        ${bar(94,'thin','acc')}
        <div class="muted" style="font-size:11px;margin-top:8px">2d 18h 后重置</div>
      </div>`)}
    </div>
    <div class="grid g3 mb16">
      ${D.plans.map(p=>`
        <div class="card" style="border-color:${p.now?'#111':'#E6E6E6'}">
          <div class="card-b" style="padding:18px">
            <div style="display:flex;align-items:center;gap:8px">
              <span style="font-size:14px;font-weight:600">${p.n}</span>
              ${p.now?'<span class="tag acc">当前</span>':''}
            </div>
            <div style="display:flex;align-items:baseline;gap:3px;margin-top:12px">
              <span style="font-size:32px;font-weight:500;letter-spacing:-.04em">$${p.price}</span>
              <span class="muted" style="font-size:11px">${p.unit}</span>
            </div>
            <div class="muted" style="font-size:10.5px;margin-top:4px">${p.seats}</div>
            <div style="margin-top:14px;display:flex;flex-direction:column;gap:7px">
              ${p.feats.map(f=>`<div style="display:flex;align-items:center;gap:7px;font-size:11.5px;color:#3F3F46">${icon('check',12)} ${f}</div>`).join('')}
            </div>
            <button class="btn ${p.now?'':'primary'}" style="width:100%;justify-content:center;margin-top:16px" data-act="${p.now?'current-plan':'upgrade'}" data-id="${p.n}">${p.now?'当前套餐':'选择 '+p.n}</button>
          </div>
        </div>`).join('')}
    </div>
    <div class="grid g2">
      ${card('本月用量额度', '', `<div class="card-b">
        <div class="kv"><span>席位</span><b>12 / 20</b></div>
        <div class="kv"><span>连接器</span><b>8 / 无限</b></div>
        <div class="kv"><span>数据保留</span><b>13 个月</b></div>
        <div class="kv"><span>导出额度</span><b>无限</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px">超出席位按 $6 / 人 / 月自动计入下期账单；不限制用量采集。</p>
      </div>`)}
      ${card('账单记录', '', `<div class="card-b flush">
        ${[['2026-11','11/01','$72.00','已支付'],['2026-10','10/01','$72.00','已支付'],['2026-09','09/01','$60.00','已支付']].map(x=>`
          <div class="row"><span class="m">${x[0]}</span><div><div>Team · 月度</div><div class="sub">${x[1]} 出账</div></div><div class="r">${x[2]}</div><span class="tag ok">${x[3]}</span></div>`).join('')}
      </div>`)}
    </div>`;
};

/* 15. 周期对比 */
pages.compare = () => {
  const dim = state.compareDim;
  const set = dim === 'projects'
    ? D.projects.map(p=>({ n:p.n, a:p.v, b:null, mom:null }))
    : dim === 'models'
      ? D.models.map(m=>({ n:m.n, a:m.v, b:null, mom:null }))
      : D.members.map(m=>({ n:m.n, a:m.v, b:m.mom ? Math.round(m.v/(1+m.mom/100)) : null, mom:m.mom || null }));
  const r = D.ranges[state.range];
  const prev = r.mom ? Math.round(r.spent / (1 + r.mom / 100)) : null;
  const delta = prev == null ? null : r.spent - prev;
  const top = D.projects.length ? D.projects.slice().sort((a,b)=>b.v-a.v)[0] : null;
  const hi = D.sessions.filter(s=>s.v>20), mid = D.sessions.filter(s=>s.v>5 && s.v<=20), lo = D.sessions.filter(s=>s.v<=5);
  const sum = a => a.reduce((s,x)=>s+(Number(x.v)||0),0);
  return pageHead('周期对比', '本期 vs 上期，找出增量来自哪里', `
      <div class="select">本期 11/01 — 11/19 ${icon('down',11)}</div>
      <div class="select">对比 10/01 — 10/19 ${icon('down',11)}</div>
      <button class="btn primary" data-act="export-csv">${icon('down',13)} 导出</button>
    `) + `
    ${kpiRow([
      { k:'本期', v:money(r.spent), d:r.label + ' · ' + r.sessions + ' 条会话' },
      { k:'上期', v:prev==null?'—':money(prev), d:prev==null?'暂无上期同窗口数据':'同窗口整体推算' },
      { k:'变化', v:delta==null?'—':(delta>0?'+':'-')+money(Math.abs(delta)), d:delta==null?'整体环比需接入服务端':'<span class="'+(delta>0?'up':'down')+'">'+(r.mom>0?'+':'')+r.mom+'%</span>', badge:delta==null?undefined:(delta>0?'上升':'下降'), badgeCls:delta==null?undefined:(delta>0?'warn':'ok') },
      { k:'最大来源', v:top?esc(top.n):'—', d:top?('占 '+top.share+'%'):'暂无项目数据' }
    ])}
    <div class="grid g2 mb16">
      ${card('模型并排', `${(D.models[0] || {}).n || '模型'} vs ${(D.models[1] || {}).n || '—'}`, `<div class="card-b">
        <div class="kv"><span>每次调用成本</span><b>${money((D.models[0] || {}).v / Math.max(1, ((D.models[0] || {}).calls || 1)))} vs ${D.models[1] ? money(D.models[1].v / Math.max(1, D.models[1].calls || 1)) : '—'}</b></div>
        <div class="kv"><span>一次通过</span><b>${(D.models[0] || {}).oneShot ?? '—'}% vs ${(D.models[1] || {}).oneShot ?? '—'}%</b></div>
        <div class="kv"><span>缓存命中</span><b>${(D.models[0] || {}).cache ?? '—'}% vs ${(D.models[1] || {}).cache ?? '—'}%</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.6">${D.models[1] ? '按任务类型选择，而不是全局换模型。' : '当前区间只有一个模型；接入更多工具后这里会并排对比。'}</p>
      </div>`)}
      ${card('Cohorts', '按会话成本分档', `<div class="card-b">
        <div class="kv"><span>高成本（> $20）</span><b>${hi.length} 条 · ${money(Math.round(sum(hi)))}</b></div>
        <div class="kv"><span>中成本（$5–20）</span><b>${mid.length} 条 · ${money(Math.round(sum(mid)))}</b></div>
        <div class="kv"><span>低成本（< $5）</span><b>${lo.length} 条 · ${money(Math.round(sum(lo)))}</b></div>
      </div>`)}
    </div>
    <div class="tabs" id="compareTabs">
      <button data-tab="people" class="${dim==='people'?'on':''}">按人</button>
      <button data-tab="projects" class="${dim==='projects'?'on':''}">按项目</button>
      <button data-tab="models" class="${dim==='models'?'on':''}">按模型</button>
      <span class="ind"></span>
    </div>
    ${card('', '', tableHTML(
      ['对象','本期','上期','变化','变化率','趋势'].map(n=>({n, cls:['本期','上期','变化','变化率'].includes(n)?'r':''})),
      set.slice().sort((a,b)=>b.a-a.a).map(x=>{
        const diff = x.a - x.b;
        return { cells:[
          { v:`<span class="strong">${x.n}</span>` },
          { v:`<span class="num">${money(x.a)}</span>`, cls:'r' },
          { v:x.b==null?'<span class="muted">—</span>':`<span class="num muted">${money(x.b)}</span>`, cls:'r' },
          { v:diff==null?'<span class="muted">—</span>':`<span class="num" style="color:${diff>0?'#C92A2A':'#2B8A3E'}">${diff>0?'+':'-'}${money(Math.abs(diff))}</span>`, cls:'r' },
          { v:x.mom==null?'<span class="muted">—</span>':`<span class="m">${x.mom>0?'+':''}${x.mom}%</span>`, cls:'r' },
          { v:x.mom==null?'<span class="muted">—</span>':`<span style="display:flex;justify-content:flex-end">${miniBar(Math.min(100, Math.abs(x.mom)*2), diff>0?'red':'green')}</span>`, cls:'r' }
        ]};
      }), {}))}
    <div class="grid g2 mt16">
      ${card('增量瀑布', '本期 − 上期', `<div class="card-b">
        <p class="muted" style="font-size:11px;line-height:1.7">按对象定位增量需要上期同窗口的分对象明细；当前快照只有整体环比${r.mom ? ('（' + (r.mom>0?'+':'') + r.mom + '%）') : ''}。服务端 /usage 支持 from/to 窗口，后续版本可在此扩展逐对象瀑布。</p>
      </div>`)}
      ${card('结论', '', `<div class="card-b">
        <p style="font-size:12.5px;line-height:1.7">${delta==null ? '暂无上期同窗口数据，暂不能计算增量构成。' : (delta>0 ? '本期比上期多花 <b class="num">'+money(Math.abs(delta))+'</b>（'+(r.mom>0?'+':'')+r.mom+'%），金额最大的是 <b>'+esc(top?top.n:'—')+'</b>。' : '本期比上期少花 <b class="num">'+money(Math.abs(delta))+'</b>（'+(r.mom>0?'+':'')+r.mom+'%）。')}</p>
        <div class="hr"></div>
        <div class="kv"><span>高成本会话</span><b>${hi.length} 条 · ${money(Math.round(sum(hi)))}</b></div>
        <div class="kv"><span>待处理建议</span><b>${(D.findings||[]).length} 条</b></div>
        <button class="btn sm" style="width:100%;justify-content:center;margin-top:14px" data-act="goto-optimize">查看优化建议</button>
      </div>`)}
    </div>`;
};

/* 16. 设置 */
pages.panel = () => {
  const role = ROLE;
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

pages.settings = () => {
  return pageHead('设置', '工作区、数据保留、API Key 与导出', `
      <button class="btn primary" data-act="save">保存</button>
    `) + `
    <div class="grid g2">
      ${card('工作区', '', `<div class="card-b">
        <div style="margin-bottom:12px"><div class="muted" style="font-size:10.5px;margin-bottom:5px">工作区名称</div><div class="input" style="width:100%"><input id="f-wsname" placeholder="工作区名称" style="width:100%"></div></div>
        <div style="margin-bottom:12px"><div class="muted" style="font-size:10.5px;margin-bottom:5px">币种</div><div class="select" data-opts="USD · 美元|CNY · 人民币|EUR · 欧元" style="width:100%;justify-content:space-between">USD · 美元 ${icon('down',11)}</div></div>
        <div><div class="muted" style="font-size:10.5px;margin-bottom:5px">时区</div><div class="select" data-opts="Asia/Shanghai (UTC+8)|UTC|Asia/Tokyo|America/Los_Angeles" style="width:100%;justify-content:space-between">Asia/Shanghai (UTC+8) ${icon('down',11)}</div></div>
        <div class="hr"></div>
        <div class="kv"><span>工作区 ID</span><b class="mono">ws_9f21c4</b></div>
        <div class="kv"><span>创建于</span><b>2026-08-12</b></div>
      </div>`)}
      ${card('数据与隐私', '', `<div class="card-b">
        <div class="kv"><span>只采元数据</span><b class="tag ok">强制</b></div>
        <div class="kv"><span>数据保留</span><b>13 个月</b></div>
        <div class="kv"><span>本地聚合</span><b class="tag ok">已开启</b></div>
        <div class="kv"><span>原始会话</span><b>不采集</b></div>
        <div class="hr"></div>
        <p class="muted" style="font-size:11px;line-height:1.65">Meter 只接收 token、模型、项目、时间与成本等元数据。原始 prompt、代码与会话内容始终留在开发者本机。</p>
        <div style="display:flex;gap:8px;margin-top:12px"><button class="btn sm" data-act="export-data">导出全部数据</button><button class="btn sm" data-act="delete-data" style="color:#C92A2A">删除工作区数据</button></div>
      </div>`)}
      ${card('API Key', '用于自建接入与报表', `<div class="card-b">
        <div class="mono-block"><code>mtr_live_9f21c4••••••••8d2a</code><button class="copybtn press" data-act="copy" data-id="mtr_live_9f21c4-8d2a">复制</button></div>
        <div style="display:flex;align-items:center;gap:8px;margin-top:10px"><span class="tag ok">启用</span><span class="muted" style="font-size:10.5px">创建于 09/02 · 最近使用 2 分钟前</span></div>
        <div class="hr"></div>
        <div class="kv"><span>只读</span><b>是</b></div>
        <div class="kv"><span>速率限制</span><b>120 次 / 分钟</b></div>
        <button class="btn sm" style="margin-top:10px" data-act="rotate-key">轮换 Key</button>
      </div>`)}
      ${card('通知', '', `<div class="card-b flush">
        ${[['预算 80% 预警','飞书 · 邮件',true],['预算 100% 阻断','飞书 · 邮件 · 短信',true],['每日晨报','邮件 · 8:00',true],['新连接器接入','飞书',false]].map(x=>`
          <div class="row"><div><div>${x[0]}</div><div class="sub">${x[1]}</div></div>
            <button class="sw ${x[2]?'on':''} press" data-act="toggle-notify" style="margin-left:auto"><i></i></button></div>`).join('')}
      </div>`)}
      ${card('导出与集成', '', `<div class="card-b">
        <div class="kv"><span>CSV 账单</span><b>可用</b></div>
        <div class="kv"><span>Webhook</span><b>已配置 1 个</b></div>
        <div class="kv"><span>飞书机器人</span><b>已连接</b></div>
        <div class="kv"><span>财务系统</span><b class="muted">未连接</b></div>
        <button class="btn sm" style="margin-top:10px" data-act="export-csv">导出本月账单</button>
      </div>`)}
      ${card('桌面端', '窗口关闭与托盘', `<div class="card-b flush">
        <div class="row"><div><div>关闭时后台运行</div><div class="sub">关闭窗口时隐藏到系统托盘（而非退出）</div></div>
          <button class="sw press" id="swBg" style="margin-left:auto"><i></i></button></div>
        <div class="row"><div><div>托盘常驻</div><div class="sub">通知区常驻猫头鹰图标 · 左键打开 · 右键菜单</div></div><b class="tag ok">已启用</b></div>
        <div class="row"><div><div>真正退出</div><div class="sub">右键托盘图标 →「退出 CostGauge」</div></div><b class="muted" style="font-size:11px">托盘菜单</b></div>
      </div>`)}
      ${card('危险操作', '', `<div class="card-b">
        <p class="muted" style="font-size:11px;line-height:1.6;margin-bottom:10px">以下操作不可撤销，请确认影响范围。</p>
        <div class="kv"><span>断开所有连接器</span><b><button class="btn sm" data-act="disconnect-all">执行</button></b></div>
        <div class="kv"><span>清空历史用量</span><b><button class="btn sm" data-act="delete-data">执行</button></b></div>
        <div class="kv"><span>删除工作区</span><b><button class="btn sm" style="color:#C92A2A" data-act="delete-ws">执行</button></b></div>
      </div>`)}
    ${card('价格覆盖', '每百万 token', `<div class="card-b">
        <div class="kv"><span>claude-sonnet-4-5</span><b>$3 / $15</b></div>
        <div class="kv"><span>claude-opus-4-5</span><b>$15 / $75</b></div>
        <div class="kv"><span>gpt-5.1</span><b>$2.5 / $10</b></div>
        <div class="mono-block" style="margin-top:10px"><code>meter price set my-model --input 0.27 --output 1.10</code><button class="copybtn" data-act="copy" data-id="meter price set my-model --input 0.27 --output 1.10">复制</button></div>
      </div>`)}
      ${card('模型别名', '代理改写模型名时用', `<div class="card-b">
        <div class="kv"><span>my-proxy-opus</span><b>claude-opus-4-5</b></div>
        <div class="kv"><span>auto-genius</span><b>gpt-5.1</b></div>
        <div class="hr"></div>
        <div class="mono-block"><code>meter model-alias my-proxy-opus claude-opus-4-5</code><button class="copybtn" data-act="copy" data-id="meter model-alias my-proxy-opus claude-opus-4-5">复制</button></div>
      </div>`)}
      ${card('快捷键', '', `<div class="card-b">
        <div class="kv"><span>命令面板</span><b class="mono">⌘K</b></div>
        <div class="kv"><span>展开 / 收缩侧栏</span><b class="mono">⌘B</b></div>
        <div class="kv"><span>同步</span><b class="mono">R</b></div>
        <div class="kv"><span>切换周期</span><b class="mono">1-6</b></div>
      </div>`)}
    </div>`;
};
/* ============================================================
   路由与交互
   ============================================================ */
const view = $('#view');
const main = $('#main');

function navGroupOf(page) {
  for (const g of NAV) if (g.items.some(i => i.id === page)) return g;
  return NAV[0];
}

const GROUP_ICON = { '监控':'grid', '治理':'shield', '团队':'users', '分析':'compare' };
let sideCollapsed = false;
let collapsedGroups = new Set();
try { sideCollapsed = localStorage.getItem('meter.side') === 'collapsed'; } catch (e) {}
try { collapsedGroups = new Set(JSON.parse(localStorage.getItem('meter.groups') || '[]')); } catch (e) {}

function applySideState() {
  const app = $('.app');
  if (app) app.classList.toggle('side-collapsed', sideCollapsed);
  const btn = $('#sideToggle');
  if (btn) btn.classList.toggle('on', sideCollapsed);
  try { localStorage.setItem('meter.side', sideCollapsed ? 'collapsed' : 'expanded'); } catch (e) {}
}

function renderRailNav() {
  const side = $('#side');
  if (!side) return;
  applySideState();
  const cur = navGroupOf(state.page);
  side.innerHTML = `
    <div class="side-brand">
      <span class="logo"><img src="logo.png?v=2" alt="CostGauge"></span>
      <div class="brand-txt"><b>CostGauge</b><span class="sub">AI 成本治理</span></div>
      <button class="side-toggle press" id="sideToggle" title="展开 / 收缩（⌘B）">
        <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M15 6l-6 6 6 6"/></svg>
      </button>
    </div>
    <div class="side-nav">
      ${NAV.map(g => `
        <div class="navgroup ${collapsedGroups.has(g.g)?'collapsed':''} ${cur.g===g.g?'has-active':''}" data-g="${g.g}">
          <button class="navgroup-h" data-group="${g.g}" data-label="${g.g}" title="${g.g}">
            <span class="glabel">${g.g}</span>
            <span class="gshort">${g.g[0]}</span>
            <svg class="gchev" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M6 9l6 6 6-6"/></svg>
          </button>
          <div class="navgroup-b"><div class="navgroup-in">
            ${g.items.map(it => `
              <button class="nav ${state.page===it.id?'on':''}" data-page="${it.id}" title="${it.n}">
                ${icon(it.ic)}
                <span>${it.n}</span>
                ${it.b ? `<span class="nbadge ${it.bc==='bad'?'bad':(it.bc||'')}">${it.b}</span>` : ''}
              </button>`).join('')}
          </div></div>
        </div>`).join('')}
    </div>
    <div class="side-foot">
      <div class="side-status"><span class="pulse"></span><div><b id="footConn">采集正常</b><span id="footSub">12 个连接器 · 本机</span></div></div>
      <div class="side-meta"><span>设备</span><span class="mono">local</span></div>
      <button class="foot-link" data-page="settings">${icon('gear',13)} 设置与导出</button>
    </div>`;
  side.querySelector('#sideToggle')?.addEventListener('click', () => {
    sideCollapsed = !sideCollapsed;
    applySideState();
    renderRailNav();
  });
  side.querySelectorAll('.navgroup-h').forEach(h => {
    h.addEventListener('click', () => {
      const name = h.dataset.group;
      if (sideCollapsed) {
        sideCollapsed = false;
        applySideState();
        const g = NAV.find(x => x.g === name);
        if (g) gotoPage(g.items[0].id);
        return;
      }
      if (collapsedGroups.has(name)) collapsedGroups.delete(name);
      else collapsedGroups.add(name);
      try { localStorage.setItem('meter.groups', JSON.stringify([...collapsedGroups])); } catch (e) {}
      renderRailNav();
    });
  });
}

/* 布局切换：侧边导航（rail）↔ 顶部导航（topnav）
   顶部模式：一级域横排在上，二级子页在下一行，可横向滚动切换。 */
let navMode = 'side';
try { navMode = localStorage.getItem('meter.navmode') === 'top' ? 'top' : 'side'; } catch (e) {}
try { if (new URLSearchParams(location.search).get('nav') === 'top') navMode = 'top'; } catch (e) {}

function applyNavMode() {
  const app = $('.app');
  if (app) app.classList.toggle('topnav-mode', navMode === 'top');
  const mb = $('#menubtn');
  if (mb) {
    mb.classList.toggle('on', navMode === 'top');
    mb.title = navMode === 'top' ? '切换为侧边导航' : '切换为顶部导航';
    mb.setAttribute('aria-pressed', navMode === 'top' ? 'true' : 'false');
  }
}

function renderTopNav() {
  const top = $('#topnav'), sub = $('#subnav');
  if (!top || !sub) return;
  const cur = navGroupOf(state.page);
  top.innerHTML = NAV.map(g => `<button class="tk ${cur.g === g.g ? 'on' : ''}" data-group="${g.g}">${g.g}</button>`).join('');
  top.querySelectorAll('[data-group]').forEach(b => b.addEventListener('click', () => {
    const g = NAV.find(x => x.g === b.dataset.group);
    if (g) gotoPage(g.items[0].id);
  }));
  sub.innerHTML = cur.items.map(it => `<button class="sk ${state.page === it.id ? 'on' : ''}" data-page="${it.id}">${it.n}${it.b ? '<i class="sdot"></i>' : ''}</button>`).join('');
  sub.querySelectorAll('[data-page]').forEach(b => b.addEventListener('click', () => gotoPage(b.dataset.page)));
}

function syncTopNav() {
  applyNavMode();
  if (navMode === 'top') renderTopNav();
}

function renderDeckNav() {
  const top = $('#topnav');
  const sub = $('#subnav');
  const cur = navGroupOf(state.page);
  if (top) {
    top.innerHTML = NAV.map(g => `<button class="dk-tab ${cur.g===g.g?'on':''}" data-group="${g.g}">${g.g}</button>`).join('');
    top.querySelectorAll('[data-group]').forEach(b => b.addEventListener('click', () => {
      const g = NAV.find(x => x.g === b.dataset.group);
      if (g) gotoPage(g.items[0].id);
    }));
  }
  if (sub) {
    sub.innerHTML = cur.items.map(it => `<button class="dk-page ${state.page===it.id?'on':''}" data-page="${it.id}">${it.n}${it.b?'<i class="dk-dot"></i>':''}</button>`).join('');
    sub.querySelectorAll('[data-page]').forEach(b => b.addEventListener('click', () => gotoPage(b.dataset.page)));
  }
}

function renderCommandNav() {
  const bar = $('#cmdbar');
  const cur = navGroupOf(state.page);
  const item = cur.items.find(x => x.id === state.page) || { n: '' };
  if (bar) bar.innerHTML = `<span class="cb-crumb">${cur.g}</span><span class="cb-slash">/</span><b>${item.n}</b>`;
  const dock = $('#cmdDock');
  if (dock) {
    const quick = ['overview','usage','optimize','budgets','reconcile','connectors'];
    const all = NAV.flatMap(g => g.items);
    dock.innerHTML = quick.map(id => {
      const it = all.find(x => x.id === id);
      return it ? `<button class="dock-i ${state.page===id?'on':''}" data-page="${id}">${icon(it.ic,14)}<span>${it.n}</span></button>` : '';
    }).join('') + `<button class="dock-i dock-all" data-page="__all">${icon('grid',14)}<span>全部</span></button>`;
    dock.querySelectorAll('[data-page]').forEach(b => b.addEventListener('click', () => {
      if (b.dataset.page === '__all') { openOmni(); return; }
      gotoPage(b.dataset.page);
    }));
  }
}

function renderNav() {
  const shell = document.body.dataset.shell || 'side';
  if (shell === 'rail') return renderRailNav();
  if (shell === 'deck') return renderDeckNav();
  if (shell === 'command') return renderCommandNav();
  renderSideNav();
}

function renderSideNav() {
  const side = $('#side');
  if (!side) return;
  side.innerHTML = NAV.map(g => `
    <div class="navgroup">
      <div class="navlabel">${g.g}</div>
      ${g.items.map(it => `
        <button class="nav ${state.page===it.id?'on':''}" data-page="${it.id}">
          ${icon(it.ic)}
          <span>${it.n}</span>
          ${it.b ? `<span class="nbadge ${it.bc==='bad'?'':(it.bc||'')}" ${it.bc==='bad'?'style="background:#C92A2A"':''}>${it.b}</span>` : ''}
        </button>`).join('')}
    </div>`).join('');
}

/* 设置页：关闭时后台运行开关（走 Wails 桥接；浏览器模式隐藏） */
function initDesktopSettings() {
  const sw = $('#swBg');
  if (!sw) return;
  const api = window.go && window.go.main && window.go.main.App;
  if (!api || !api.DesktopSettings) { sw.style.display = 'none'; return; }
  const apply = v => sw.classList.toggle('on', !!v);
  Promise.resolve(api.DesktopSettings()).then(s => apply(s && s.background)).catch(() => {});
  sw.addEventListener('click', () => {
    const on = !sw.classList.contains('on');
    apply(on);
    try { api.SetBackgroundRunning(on); } catch (e) {}
  });
}

function applyRoleGate(){
  if (ROLE === 'admin') return;
  $$('.nav[data-page]').forEach(b => { if (!allowed(b.dataset.page)) b.style.display = 'none'; });
  $$('.navgroup').forEach(g => { const any = Array.from(g.querySelectorAll('.nav[data-page]')).some(b => b.style.display !== 'none'); if (!any) g.style.display = 'none'; });
  $$('#topnav .tk[data-group]').forEach(tk => { const grp = NAV.find(x => x.g === tk.dataset.group); const any = grp && grp.items.some(it => allowed(it.id)); if (!any) tk.style.display = 'none'; });
  $$('#subnav .sk[data-page]').forEach(b => { if (!allowed(b.dataset.page)) b.style.display = 'none'; });
}

function bindPanel(){
  const t = $('#panelTabs');
  if (t) t.querySelectorAll('[data-ptab]').forEach(b => b.addEventListener('click', () => { state.panelTab = b.dataset.ptab; render(false); }));
  document.querySelectorAll('.p-ring').forEach(el => {
    const off = el.getAttribute('data-off');
    const c = parseFloat(el.getAttribute('stroke-dasharray')) || 0;
    el.style.strokeDashoffset = c;
    requestAnimationFrame(() => { el.style.strokeDashoffset = off; });
  });
}

function afterRender(animate) {
  if (animate) {
    view.classList.remove('enter');
    void view.offsetWidth;
    view.classList.add('enter');
  }
  $$('.reveal').forEach((el,i) => {
    el.style.transitionDelay = (i % 6) * 30 + 'ms';
    io.observe(el);
  });
  initTabs();
  bindHoldRows();
  bindChart();
  bindSearch();
  bindWinScroll();
  initDesktopSettings();
  if (new URLSearchParams(location.search).get('static') === '1') {
    $$('.reveal').forEach(el => el.classList.add('in'));
    if (!document.getElementById('__staticcss')) { const st = document.createElement('style'); st.id = '__staticcss'; st.textContent = '*,*::before,*::after{animation:none !important;transition:none !important}.reveal{opacity:1 !important;transform:none !important}'; document.head.appendChild(st); }
  }
  applyRoleGate();
  bindPanel();
  const seg = $('#rangeSeg');
  if (seg) seg.addEventListener('click', e => {
    const b = e.target.closest('button[data-r]');
    if (!b) return;
    state.range = b.dataset.r;
    render(true);
    toast('时间范围：' + D.ranges[state.range].label);
  });
}

const io = new IntersectionObserver(es => es.forEach(e => {
  if (e.isIntersecting) { e.target.classList.add('in'); io.unobserve(e.target); }
}), { threshold: .06 });

function initTabs() {
  $$('.tabs').forEach(tabs => {
    const ind = tabs.querySelector('.ind');
    const on = tabs.querySelector('button.on');
    if (ind && on) {
      ind.style.width = on.offsetWidth + 'px';
      ind.style.transform = `translateX(${on.offsetLeft}px)`;
    }
  });
}

function bindChart() {
  const chart = $('#mainChart');
  if (!chart) return;
  const tip = $('#chartTip');
  chart.addEventListener('mousemove', e => {
    const hit = e.target.closest('.hit');
    if (!hit) { tip.classList.remove('on'); return; }
    const r = chart.getBoundingClientRect();
    tip.textContent = `${hit.dataset.l} · $${Number(hit.dataset.v).toLocaleString('en-US')}`;
    tip.style.left = (e.clientX - r.left) + 'px';
    tip.style.top = (e.clientY - r.top - 6) + 'px';
    tip.classList.add('on');
  });
  chart.addEventListener('mouseleave', () => tip.classList.remove('on'));
}

function bindSearch() {
  const uq = $('#usageQ');
  if (uq) {
    const applyUsage = () => {
      state.filters.q = uq.value;
      const q = uq.value.trim().toLowerCase();
      $$('#usageTable tbody tr').forEach(tr => {
        tr.style.display = !q || tr.textContent.toLowerCase().includes(q) ? '' : 'none';
      });
    };
    uq.addEventListener('input', applyUsage);
    if (uq.value) applyUsage();
  }
  const sq = $('#sessQ');
  if (sq) sq.addEventListener('input', () => filterTable(sq.value));
  const aq = $('#auditQ');
  if (aq) aq.addEventListener('input', () => filterTable(aq.value));
}

function filterTable(q) {
  q = (q || '').trim().toLowerCase();
  $$('#view table.tbl tbody tr').forEach(tr => {
    tr.style.display = !q || tr.textContent.toLowerCase().includes(q) ? '' : 'none';
  });
}

function bindHoldRows() {
  $$('#view tbody tr, #view .row[data-act]').forEach(el => {
    if (el.dataset.holdBound) return; // 幂等：滚动追加后不重复绑定
    el.dataset.holdBound = '1';
    let t = null, long = false, ox = 0, oy = 0;
    el.addEventListener('pointerdown', e => {
      long = false; ox = e.clientX; oy = e.clientY;
      t = setTimeout(() => {
        long = true;
        el.classList.add('hold');
        toast('已选中 · 可批量操作');
      }, 520);
    });
    el.addEventListener('pointermove', e => {
      if (t && Math.hypot(e.clientX - ox, e.clientY - oy) > 8) { clearTimeout(t); t = null; }
    });
    ['pointerup','pointerleave','pointercancel'].forEach(ev => el.addEventListener(ev, () => {
      if (t) { clearTimeout(t); t = null; }
      setTimeout(() => el.classList.remove('hold'), 800);
    }));
    el.addEventListener('click', e => {
      if (long) { e.stopPropagation(); e.preventDefault(); long = false; }
    }, true);
  });
}

/* ---- 会话表窗口化渲染 ----
   300 行全量进 DOM 会让首次布局吃掉 ~85ms（innerHTML 后 main.scrollTop=0
   强制同步 layout）。首屏只放 80 行，滚近底部再增量追加 50 行，
   DOM 常驻 ≤130 行，视觉上与全量表无差别。 */
const WIN = { first: 80, step: 50, margin: 700 };

function maybeAppendRows() {
  if (render._appending || !state._sessMore || !state._sessMore.rest.length) return;
  if (main.scrollTop + main.clientHeight < main.scrollHeight - WIN.margin) return;
  render._appending = true;
  try {
    const chunk = state._sessMore.rest.splice(0, WIN.step);
    const tb = document.getElementById('sessTbody');
    if (tb) {
      tb.insertAdjacentHTML('beforeend', chunk.map(r => rowHTML(r, true)).join(''));
      bindHoldRows();
    }
    if (!state._sessMore.rest.length) {
      const foot = document.getElementById('sessMoreNote');
      if (foot) foot.textContent = `已显示全部 ${state._sessMore.total} 条`;
    }
  } finally { render._appending = false; }
}

function bindWinScroll() {
  if (state._sessMore) maybeAppendRows();
  if (main.dataset.winBound) return;
  main.dataset.winBound = '1';
  main.addEventListener('scroll', maybeAppendRows, { passive: true });
}

function render(animate) {
  const id = state.page;
  try {
    state._sessMore = null; // 会话表增量窗口只在当前页有效
    renderNav();
    syncTopNav();
    const html = pages[id] ? pages[id]() : `<div class="empty-state"><b>页面不存在</b><span>${id}</span></div>`;
    view.innerHTML = html;
    main.scrollTop = 0;
    afterRender(animate !== false);
    const t = TITLES[id] || ['Meter', ''];
    document.title = `${t[0]} · CostGauge`;
    syncRangeInd();
  } catch (err) {
    console.error('[meter] render failed', err);
    view.innerHTML = `<div class="empty-state"><div class="es-ico">!</div><b>页面渲染失败</b><span>${String(err && err.message || err)}</span></div>`;
  }
}

function gotoPage(id) {
  if (!pages[id]) return;
  if (!allowed(id)) return;
  state.page = id;
  location.hash = '#' + id;
  render(true);
  const side = $('#side');
	if (side) side.classList.remove('on');
}

/* ---------------- 事件委托 ---------------- */
view.addEventListener('click', e => {
  const page = e.target.closest('[data-page]');
  if (page) { gotoPage(page.dataset.page); return; }

  const tabBtn = e.target.closest('.tabs button[data-tab]');
  if (tabBtn) {
    const tabs = tabBtn.closest('.tabs');
    tabs.querySelectorAll('button').forEach(x => x.classList.toggle('on', x === tabBtn));
    if (tabs.id === 'usageTabs') state.usageTab = tabBtn.dataset.tab;
    if (tabs.id === 'spendTabs') state.spendTab = tabBtn.dataset.tab;
    if (tabs.id === 'compareTabs') state.compareDim = tabBtn.dataset.tab;
    render(false);
    return;
  }

  const sel = e.target.closest('.select');
  if (sel) { cycleSelect(sel); return; }

  const draw = e.target.closest('[data-draw]');
  if (draw) { openDrawer(draw.dataset.draw, draw.dataset.id); return; }
  const act = e.target.closest('[data-act]');
  if (act) { doAction(act.dataset.act, act); return; }
});

const SELECT_SETS = [
  ['团队', ['全部团队','后端','数据','移动','平台']],
  ['连接器', ['全部连接器','Claude Code','Cursor','Codex','Copilot']],
  ['工具', ['全部工具','Claude Code','Cursor','Codex','Copilot']],
  ['项目', ['全部项目']],
  ['模型', ['全部模型','Sonnet 4.5','GPT-5.1','Opus 4.5','Gemini 3 Pro']],
  ['操作者', ['全部操作者']],
  ['最近', ['最近 7 天','最近 30 天','本月','上个月']],
  ['影响', ['全部影响','高','中','低']],
  ['类别', ['全部类别','模型','上下文','工具','习惯']],
  ['类型', ['全部类型','策略','预算','接入','成员']],
  ['状态', ['全部状态','已连接','延迟','待授权']]
];

function cycleSelect(el) {
  const opts = el.dataset.opts
    ? el.dataset.opts.split('|')
    : (SELECT_SETS.find(x => el.textContent.includes(x[0])) || [null, ['全部', '选项一', '选项二']])[1];
  const cur = el.dataset.cur || opts[0];
  const i = (opts.indexOf(cur) + 1) % opts.length;
  const val = opts[i];
  el.dataset.cur = val;
  el.innerHTML = val + ' ' + icon('down', 11);
  if (!val.startsWith('全部')) filterTable(val.split(' ')[0]);
  else filterTable('');
  toast('筛选：' + val);
}

function doAction(act, el) {
  const id = el.dataset.id;
  switch (act) {
    case 'export': case 'export-csv': {
      exportCSV();
      return;
    }
    case 'goto-budgets': return gotoPage('budgets');
    case 'goto-reconcile': return gotoPage('reconcile');
    case 'goto-optimize': return gotoPage('optimize');
    case 'goto-connectors': return gotoPage('connectors');
    case 'goto-policies': return gotoPage('policies');
    case 'new-budget': return openDrawer('add-budget');
    case 'edit-budget': return openDrawer('add-budget');
    case 'add-connector': { state.wizard = 1; return openDrawer('wizard'); }
    case 'open-connector': return openDrawer('connector', id);
    case 'open-project': {
      const p = D.projects.find(x => x.n === id);
      return p ? openDrawer('project', p.n) : null;
    }
    case 'open-finding': return openDrawer('finding', id);
    case 'open-model': return openDrawer('model', id);
    case 'toggle-finding': {
      const d = el.parentElement.querySelector('.finding-detail');
      if (d) d.style.display = d.style.display === 'none' ? 'block' : 'none';
      return;
    }
    case 'resolve': {
      state.resolved.add(id);
      render(false);
      toast('已标记处理 · 本次会话生效');
      return;
    }
    case 'assign': return toast('已指派给该项目的负责人');
    case 'recon': {
      state.reconciled.add(id);
      render(false);
      toast(id + ' 已核对并锁定');
      return;
    }
    case 'recon-all': {
      D.projects.forEach(p => state.reconciled.add(p.n));
      render(false);
      toast('本月 5 个项目已全部核对');
      return;
    }
    case 'rec-month': {
      state.recMonth = id;
      render(false);
      toast('已切换到 ' + id + ' 月对账');
      return;
    }
    case 'toggle-policy': {
      const p = state.policies[+id];
      p.on = !p.on;
      el.classList.toggle('on', p.on);
      toast((p.on ? '已启用：' : '已停用：') + p.n);
      render(false);
      return;
    }
    case 'new-policy': return openDrawer('new-policy');
    case 'edit-policy': return openDrawer('policy', id);
    case 'invite': return openDrawer('invite');
    case 'sync-all': {
      toast('正在同步连接器…');
      setTimeout(() => toast('同步完成'), 1100);
      return;
    }
    case 'rescan': {
      toast('正在扫描最近 30 天用量…');
      setTimeout(() => toast('扫描完成 · 6 条建议，预计省 $1,458 / 月'), 1200);
      return;
    }
    case 'copy': {
      copyText(id || '');
      return;
    }
    case 'upgrade': return toast('已提交套餐变更申请 · 商务会联系你');
    case 'current-plan': return toast('当前已在 ' + id + ' 套餐');
    case 'save': return toast('设置已保存');
    case 'profile': return openDrawer('profile');
    case 'save-profile': {
      toast('个人信息已保存');
      closeDrawer();
      return;
    }
    case 'switch-account': location.href = 'login.html?switch=1'; return;
    case 'logout': location.href = 'login.html?logout=1'; return;
    case 'load-more-usage': {
      el.textContent = '没有更多了';
      el.disabled = true;
      toast('已加载全部对象');
      return;
    }
    case 'load-audit': {
      el.textContent = '没有更多了';
      el.disabled = true;
      toast('已加载全部审计记录');
      return;
    }
    case 'toggle-notify': {
      el.classList.toggle('on');
      toast(el.classList.contains('on') ? '已开启通知' : '已关闭通知');
      return;
    }
    case 'rotate-key': return toast('新 Key 已生成 · 旧 Key 24 小时后失效');
    case 'export-data': return toast('数据打包已开始，完成后邮件通知');
    case 'delete-data': return toast('需要管理员二次确认');
    case 'delete-ws': return toast('需要输入工作区名称确认');
    case 'disconnect-all': return toast('已断开连接器 · 采集暂停');
    case 'test-conn': {
      el.textContent = '测试中…';
      setTimeout(() => { el.textContent = '连接正常'; toast('握手成功 · 延迟 210ms'); }, 900);
      return;
    }
    case 'wizard-pick': { state.wizardType = id; wizardNext(); return; }
    case 'wizard-next': return wizardNext();
    case 'wizard-prev': return wizardPrev();
    case 'wizard-finish': {
      toast('连接器已添加 · 正在等待首次同步');
      closeDrawer();
      return;
    }
    case 'save-budget': {
      const name = $('#f-name')?.value.trim() || '新预算';
      const total = Number($('#f-total')?.value || 0);
      if (!total) { toast('请填写预算金额'); return; }
      state.budgets.push({ n:name, scope:'项目', period:'月度', total, used:0, th:'80%', st:'ok', owner:'李' });
      closeDrawer();
      gotoPage('budgets');
      toast('预算已创建 · ' + name + ' ' + money(total));
      return;
    }
    case 'save-invite': {
      const mail = $('#f-mail')?.value.trim();
      if (!mail || !mail.includes('@')) { toast('请输入有效邮箱'); return; }
      closeDrawer();
      toast('邀请已发送至 ' + mail);
      return;
    }
    case 'save-policy': {
      const n = $('#f-pname')?.value.trim();
      if (!n) { toast('请填写策略名称'); return; }
      state.policies.unshift({ n, d:'由管理员手动创建的新策略。', scope:'全团队', on:true, hits:0 });
      closeDrawer();
      gotoPage('policies');
      toast('策略已创建并生效');
      return;
    }
  }
}

function exportCSV() {
  const head = '对象,本月成本,占比\n';
  const body = D.projects.map(p => `${p.n},${p.v},${p.share}%`).join('\n');
  const blob = new Blob(['\ufeff' + head + body], { type: 'text/csv;charset=utf-8' });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
  a.download = 'Meter_成本账单_2026-11.csv';
  a.click();
  URL.revokeObjectURL(a.href);
  toast('已导出 · Meter_成本账单_2026-11.csv');
}

function copyText(t) {
  const ta = document.createElement('textarea');
  ta.value = t;
  document.body.appendChild(ta);
  ta.select();
  try { document.execCommand('copy'); toast('已复制到剪贴板'); }
  catch (e) { toast('复制失败，请手动选择'); }
  ta.remove();
}

/* ---------------- 抽屉 ---------------- */
function openDrawer(type, id) {
  const body = $('#drawerBody');
  const title = $('#drawerTitle');
  const sub = $('#drawerSub');
  let html = '';

  if (type === 'pr') {
    const p = D.prs.find(x => x.id === id);
    if (!p) return;
    title.textContent = 'PR ' + p.id;
    sub.textContent = p.repo + ' · ' + p.m;
    html = `
      <div class="dsec">
        <h4>概览</h4>
        <div class="kv"><span>标题</span><b>${p.t}</b></div>
        <div class="kv"><span>作者</span><b>${p.m}</b></div>
        <div class="kv"><span>AI 工具</span><b>${p.ai}</b></div>
        <div class="kv"><span>状态</span><b>${p.state==='merged'?'已合并':p.state==='review'?'评审中':'已关闭'}</b></div>
      </div>
      <div class="dsec">
        <h4>AI 成本</h4>
        <div class="kv"><span>总成本</span><b style="color:#C92A2A">${money(p.v)}</b></div>
        <div class="kv"><span>工具调用</span><b>${p.calls} 次</b></div>
        <div class="kv"><span>AI 评论</span><b>${p.cm} 条</b></div>
        <div class="kv"><span>平均每次</span><b>${money((p.v/p.calls).toFixed(3))}</b></div>
      </div>
      <div class="dsec">
        <h4>构成</h4>
        <div class="kv"><span>代码生成</span><b>${money((p.v*0.56).toFixed(1))}</b></div>
        <div class="kv"><span>评审与建议</span><b>${money((p.v*0.29).toFixed(1))}</b></div>
        <div class="kv"><span>测试补充</span><b>${money((p.v*0.15).toFixed(1))}</b></div>
      </div>
      <div class="dsec">
        <h4>说明</h4>
        <p class="muted" style="font-size:11.5px;line-height:1.7">这里统计的是 AI 在该 PR 上产生的用量与成本，不包含人工评审时间。按人工评审 25 分钟 / PR 估算，AI 评审节省约 3.2 小时。</p>
      </div>`;
  }

  if (type === 'session') {
    const s = D.sessions.find(x => x.id === id);
    if (!s) return;
    title.textContent = '会话 ' + s.id;
    sub.textContent = `${s.t} · ${s.m} · ${s.tool}`;
    html = `
      <div class="dsec">
        <h4>概览</h4>
        <div class="kv"><span>项目</span><b>${s.proj}</b></div>
        <div class="kv"><span>模型</span><b>${s.model}</b></div>
        <div class="kv"><span>时长</span><b>${s.dur}</b></div>
        <div class="kv"><span>工具调用</span><b>${s.calls} 次</b></div>
        <div class="kv"><span>成本</span><b style="color:#C92A2A">${money(s.v)}</b></div>
      </div>
      <div class="dsec">
        <h4>Token 构成</h4>
        <div class="kv"><span>输入</span><b>${s.inp}</b></div>
        <div class="kv"><span>输出</span><b>${s.out}</b></div>
        <div class="kv"><span>缓存命中</span><b>${s.cache}</b></div>
        <div class="kv"><span>缓存节省</span><b>${money((s.v*0.42).toFixed(1))}</b></div>
      </div>
      <div class="dsec">
        <h4>成本拆分</h4>
        <div class="kv"><span>模型调用</span><b>${money((s.v*0.74).toFixed(1))}</b></div>
        <div class="kv"><span>工具输出注入</span><b>${money((s.v*0.18).toFixed(1))}</b></div>
        <div class="kv"><span>重试与失败</span><b>${money((s.v*0.08).toFixed(1))}</b></div>
      </div>
      <div class="dsec">
        <h4>观察</h4>
        <p class="muted" style="font-size:11px;line-height:1.7">${s.ok==='bad'?'该会话使用 Opus 完成了确定性改写，单次成本是同类会话的 3.4 倍。建议把批量重构成切到 Sonnet。':s.ok==='warn'?'会话偏长，工具输出注入占成本 18%。可以开启输出折叠减少上下文。':'该会话缓存命中良好，成本处于同类会话的正常区间。'}</p>
        ${s.ok!=='ok'?`<div class="mono-block" style="margin-top:10px"><code>meter policy set model.default sonnet-4.5 --scope proj:atlas</code><button class="copybtn" data-act="copy" data-id="meter policy set model.default sonnet-4.5 --scope proj:atlas">复制</button></div>`:''}
      </div>
      <div class="dsec">
        <h4>说明</h4>
        <p class="muted" style="font-size:11px;line-height:1.7">这里只展示 token 与工具调用元数据。Meter 不存储也不展示 prompt、代码和模型回复内容。</p>
      </div>`;
  }

  if (type === 'usage' || type === 'member') {
    const m = D.members.find(x => x.n === id);
    if (!m) return;
    title.textContent = m.n;
    sub.textContent = m.r;
    html = `
      <div class="dsec">
        <h4>本月</h4>
        <div style="display:flex;align-items:baseline;gap:6px"><span style="font-size:30px;font-weight:500;letter-spacing:-.03em">${money(m.v)}</span><span class="muted" style="font-size:11px">/ 人均 ${money(Math.round(D.members.reduce((s,x)=>s+(x.v||0),0)/Math.max(1,D.members.length)))}</span></div>
        <div style="margin-top:10px">${bar(m.v/Math.max(1,...D.members.map(x=>x.v||0))*100)}</div>
        <div class="muted" style="font-size:10.5px;margin-top:6px">占成员合计 ${(m.v/Math.max(1,D.members.reduce((s,x)=>s+(x.v||0),0))*100).toFixed(1)}%</div>
      </div>
      <div class="dsec">
        <h4>明细</h4>
        <div class="kv"><span>主要工具</span><b>${m.t}</b></div>
        <div class="kv"><span>调用次数</span><b>${m.calls.toLocaleString()}</b></div>
        <div class="kv"><span>Tokens</span><b>${m.tokens}</b></div>
        <div class="kv"><span>平均每次</span><b>${money((m.v/m.calls).toFixed(3))}</b></div>
        <div class="kv"><span>日限额</span><b>${m.dailyLimit ? "$" + m.dailyLimit + " / 日" : "—"}</b></div>
      </div>
      <div class="dsec">
        <h4>项目与预算</h4>
        <div class="kv"><span>项目</span><b>${esc(m.r || "—")}</b></div>
        <div class="kv"><span>角色</span><b>${esc(m.t || "成员")}</b></div>
        <div class="kv"><span>预算使用率</span><b>${m.dailyLimit && m.budgetPct ? m.budgetPct + "%" : "—"}</b></div>
      </div>
      <div class="dsec">
        <h4>最近会话</h4>
        ${D.sessions.filter(s => s.m === m.n).slice(0,3).map(s => `
          <div class="kv"><span>${s.t} · ${s.proj}</span><b>${money(s.v)}</b></div>`).join('') || '<div class="muted" style="font-size:11px">最近 7 天没有会话记录</div>'}
      </div>
      <div class="dsec">
        <div style="display:flex;gap:8px"><button class="btn gold" style="flex:1;justify-content:center" data-act="copy" data-id="${m.n}">复制成员报告</button><button class="btn" style="flex:1;justify-content:center" data-act="assign">设置日限额</button></div>
      </div>`;
  }

  if (type === 'connector') {
    const c = state.connectors.find(x => x.id === id);
    if (!c) return;
    title.textContent = c.n;
    sub.textContent = c.type + ' · ' + (c.status==='ok'?'已连接':c.status==='warn'?'延迟':'待授权');
    html = `
      <div class="dsec">
        <h4>状态</h4>
        <div class="kv"><span>连接状态</span><b>${c.status==='ok'?'<span class="tag ok">已连接</span>':c.status==='warn'?'<span class="tag warn">延迟</span>':'<span class="tag plain">待授权</span>'}</b></div>
        <div class="kv"><span>最后同步</span><b>${c.last}</b></div>
        <div class="kv"><span>同步频率</span><b>${c.sync}</b></div>
        <div class="kv"><span>今日 tokens</span><b>${c.today ? (c.today/1000).toFixed(0)+'K' : '—'}</b></div>
        <div class="kv"><span>本月成本</span><b>${money(c.v)}</b></div>
      </div>
      <div class="dsec">
        <h4>采集范围</h4>
        <p class="muted" style="font-size:11.5px;line-height:1.7">${c.note}</p>
        <div class="kv" style="margin-top:8px"><span>字段</span><b>${c.scope}</b></div>
        <div class="kv"><span>内容</span><b class="tag ok">不读取</b></div>
      </div>
      <div class="dsec">
        <h4>接入命令</h4>
        <div class="mono-block"><code>${c.cmd}</code><button class="copybtn" data-act="copy" data-id="${c.cmd}">复制</button></div>
      </div>
      <div class="dsec">
        <div style="display:flex;gap:8px">
          <button class="btn primary" style="flex:1;justify-content:center" data-act="test-conn">测试连接</button>
          <button class="btn" style="flex:1;justify-content:center" data-act="export">导出该源明细</button>
        </div>
        <button class="btn" style="width:100%;justify-content:center;margin-top:8px;color:#C92A2A" data-act="disconnect-all">断开连接器</button>
      </div>`;
  }

  if (type === 'project') {
    const p = D.projects.find(x => x.n === id);
    if (!p) return;
    title.textContent = p.n;
    sub.textContent = p.team + ' · 本月';
    html = `
      <div class="dsec">
        <h4>支出</h4>
        <div style="display:flex;align-items:baseline;gap:6px"><span style="font-size:30px;font-weight:500;letter-spacing:-.03em">${money(p.v)}</span><span class="muted" style="font-size:11px">/ 预算 ${money(p.budget)}</span></div>
        <div style="margin-top:10px">${bar(p.v/p.budget*100, p.v/p.budget>0.9?'red':'')}</div>
        <div class="muted" style="font-size:10.5px;margin-top:6px">使用率 ${(p.v/p.budget*100).toFixed(1)}% · 环比 ${p.mom>0?'+':''}${p.mom}%</div>
      </div>
      <div class="dsec">
        <h4>成员拆分</h4>
        ${D.members.filter(m => m.r.includes(p.team)).slice(0,4).map((m,i) => `
          <div class="kv"><span>${m.n} · ${m.t}</span><b>${money(Math.round(p.v*[.42,.28,.18,.12][i]))}</b></div>`).join('')}
      </div>
      <div class="dsec">
        <h4>模型</h4>
        <div class="kv"><span>Claude Sonnet 4.5</span><b>${money(Math.round(p.v*.52))}</b></div>
        <div class="kv"><span>GPT-5.1</span><b>${money(Math.round(p.v*.28))}</b></div>
        <div class="kv"><span>其他</span><b>${money(p.v-Math.round(p.v*.8))}</b></div>
      </div>
      <div class="dsec">
        <h4>建议</h4>
        <p class="muted" style="font-size:11.5px;line-height:1.7">${p.status==='risk'?'该项目预计月底超支 $310。把批量重构任务切到 Sonnet 可以覆盖这部分增量。':'当前使用率处于正常区间，保持观察即可。'}</p>
      </div>`;
  }

  if (type === 'finding') {
    const f = D.findings.find(x => x.id === id);
    if (!f) return;
    title.textContent = '优化建议';
    sub.textContent = f.lvl + '影响 · 预计每月省 ' + money(f.v);
    html = `
      <div class="dsec">
        <h4>问题</h4>
        <div style="font-size:13px;font-weight:500;margin-bottom:6px">${f.t}</div>
        <p class="muted" style="font-size:11.5px;line-height:1.7">${f.desc}</p>
      </div>
      <div class="dsec">
        <h4>影响</h4>
        <div class="kv"><span>每月可节省</span><b>${money(f.v)}</b></div>
        <div class="kv"><span>涉及 tokens</span><b>${f.tokens}</b></div>
        <div class="kv"><span>影响范围</span><b>${f.lvl==='高'?'全团队':'部分项目'}</b></div>
      </div>
      <div class="dsec">
        <h4>执行命令</h4>
        <div class="mono-block"><code>${f.cmd}</code><button class="copybtn" data-act="copy" data-id="${f.cmd}">复制</button></div>
        <p class="muted" style="font-size:10.5px;margin-top:8px">在任意已连接设备上执行，或在控制台点击下方按钮下发。</p>
      </div>
      <div class="dsec">
        <button class="btn primary" style="width:100%;justify-content:center" data-act="resolve" data-id="${f.id}">标记已处理</button>
      </div>`;
  }

  if (type === 'model') {
    const m = D.models[+id];
    if (!m) return;
    title.textContent = m.n;
    sub.textContent = m.vendor + ' · 单价 $' + m.inp + ' / $' + m.out;
    html = `
      <div class="dsec">
        <h4>本月</h4>
        <div style="display:flex;align-items:baseline;gap:6px"><span style="font-size:30px;font-weight:500;letter-spacing:-.03em">${money(m.v)}</span><span class="muted" style="font-size:11px">/ 占 ${m.share}%</span></div>
        <div style="margin-top:10px">${bar(m.share*2)}</div>
      </div>
      <div class="dsec">
        <h4>指标</h4>
        <div class="kv"><span>Tokens</span><b>${m.tokens}</b></div>
        <div class="kv"><span>缓存命中</span><b>${m.cache}%</b></div>
        <div class="kv"><span>输入价 / 输出价</span><b>$${m.inp} / $${m.out}</b></div>
        <div class="kv"><span>主要用户</span><b>—（按成员拆账见 /usage?by=member）</b></div>
      </div>
      <div class="dsec">
        <h4>建议</h4>
        <p class="muted" style="font-size:11.5px;line-height:1.7">${m.fit==='偏贵'?'该模型单价是 Sonnet 的 5 倍，建议只用于复杂架构推理；补全、注释与确定性改写切到 Sonnet。':m.fit==='可替换'?'在摘要与分类任务上可替换为更便宜的模型，质量差异小于 3%。':'当前使用方式合理，保持即可。'}</p>
      </div>`;
  }

  if (type === 'add-budget') {
    title.textContent = '新建预算';
    sub.textContent = '设置对象、金额与告警阈值';
    html = `
      <div class="dsec">
        <h4>预算对象</h4>
        <div class="input" style="width:100%;margin-bottom:8px"><input id="f-name" placeholder="预算对象名称" style="width:100%"></div>
        <div class="select" style="width:100%;justify-content:space-between">项目 ${icon('down',11)}</div>
      </div>
      <div class="dsec">
        <h4>金额与周期</h4>
        <div style="display:grid;grid-template-columns:1fr 1fr;gap:8px">
          <div class="input"><input id="f-total" type="number" placeholder="预算金额" style="width:100%"></div>
          <div class="select" style="justify-content:space-between">月度 ${icon('down',11)}</div>
        </div>
      </div>
      <div class="dsec">
        <h4>告警阈值</h4>
        <div class="kv"><span>80% 预警</span><b><span class="sw on"><i></i></span></b></div>
        <div class="kv"><span>100% 阻断</span><b><span class="sw on"><i></i></span></b></div>
        <div class="kv"><span>推送到飞书</span><b><span class="sw on"><i></i></span></b></div>
        <p class="muted" style="font-size:10.5px;margin-top:8px">超出预算后默认阻断新会话，管理员可临时提额。</p>
      </div>
      <button class="btn primary" style="width:100%;justify-content:center" data-act="save-budget">创建预算</button>`;
  }

  if (type === 'wizard') {
    const step = state.wizard || 1;
    title.textContent = '添加连接器';
    sub.textContent = '第 ' + step + ' / 3 步';
    const steps = `<div class="steps">
      <span class="step ${step>=1?'on':''}"><b>1</b>选择来源</span><span class="step-line"></span>
      <span class="step ${step>=2?'on':''}"><b>2</b>授权</span><span class="step-line"></span>
      <span class="step ${step>=3?'on':''}"><b>3</b>验证</span>
    </div>`;
    if (step === 1) {
      html = steps + `
        <div class="dsec"><h4>选择要接入的来源</h4>
          ${[['Claude Code','本地 Agent · 推荐','cc'],['Cursor','本地 IDE','cursor'],['Codex CLI','本地 Agent','codex'],['LiteLLM Gateway','自建网关','litellm']].map(x => `
            <div class="kv" style="cursor:pointer" data-act="wizard-pick" data-id="${x[0]}"><span>${x[0]} <span class="muted" style="font-size:10px">· ${x[1]}</span></span><b>${icon('right',12)}</b></div>`).join('')}
        </div>
        <button class="btn primary" style="width:100%;justify-content:center" data-act="wizard-next">下一步</button>`;
    } else if (step === 2) {
      html = steps + `
        <div class="dsec"><h4>授权方式</h4>
          <div class="kv"><span>① 在本地运行安装命令</span><b>${icon('copy',12)}</b></div>
          <div class="mono-block"><code>npx @meter/cli link --scope readonly</code><button class="copybtn" data-act="copy" data-id="npx @meter/cli link --scope readonly">复制</button></div>
          <p class="muted" style="font-size:11px;line-height:1.7;margin-top:10px">该命令只申请只读元数据权限，不会修改工具配置。完成后回到这里点击下一步。</p>
        </div>
        <div class="dsec"><h4>采集范围</h4>
          <div class="kv"><span>token / 模型 / 项目 / 时间</span><b class="tag ok">采集</b></div>
          <div class="kv"><span>prompt / 代码 / 回复</span><b class="tag bad">不采集</b></div>
        </div>
        <div style="display:flex;gap:8px"><button class="btn" style="flex:1;justify-content:center" data-act="wizard-prev">上一步</button><button class="btn primary" style="flex:1;justify-content:center" data-act="wizard-next">已完成授权</button></div>`;
    } else {
      html = steps + `
        <div class="dsec"><h4>验证连接</h4>
          <div class="kv"><span>握手</span><b class="tag ok">成功</b></div>
          <div class="kv"><span>延迟</span><b>210 ms</b></div>
          <div class="kv"><span>首次同步</span><b>已获取 1,284 条元数据</b></div>
          <div class="kv"><span>权限</span><b>只读</b></div>
        </div>
        <div class="dsec">
          <p class="muted" style="font-size:11.5px;line-height:1.7">连接后可随时在「数据接入」中暂停或断开，历史数据 7 天内清除。</p>
        </div>
        <div style="display:flex;gap:8px"><button class="btn" style="flex:1;justify-content:center" data-act="wizard-prev">上一步</button><button class="btn primary" style="flex:1;justify-content:center" data-act="wizard-finish">完成</button></div>`;
    }
  }

  if (type === 'profile') {
    const me = { name: '本地用户', email: '' };
    try {
      const hb = document.querySelector('.um-head b'), hs = document.querySelector('.um-head span');
      if (hb && hb.textContent) me.name = hb.textContent;
      if (hs) me.email = hs.textContent;
    } catch (e) {}
    title.textContent = '个人信息';
    sub.textContent = (D.team.name || '本地工作区') + ' · ' + (D.teamLink.ok ? '已接入服务端' : '未接入');
    html = `
      <div class="dsec">
        <div class="profile-head">
          <span class="pa">${esc((me.name || "用")[0])}</span>
          <div class="pn"><b>${esc(me.name)}</b><span>${esc(me.email || "—")}</span></div>
          <button class="btn sm">更换头像</button>
        </div>
      </div>
      <div class="dsec"><h4>基本信息</h4>
        <div class="input" style="width:100%"><input value="${esc(me.name)}" style="width:100%"></div>
        <div class="input" style="width:100%;margin-top:8px"><input value="${esc(me.email)}" style="width:100%"></div>
      </div>
      <div class="dsec"><h4>角色与团队</h4>
        <div class="kv"><span>角色</span><b>${D.teamLink.ok ? "服务端成员" : "本地用户"}</b></div>
        <div class="kv"><span>团队</span><b>${esc(String(D.team.name || "—"))}</b></div>
        <div class="kv"><span>席位</span><b>${D.team.seats ? (D.team.activeSeats + " / " + D.team.seats) : "—"}</b></div>
        <div class="kv"><span>登录方式</span><b>${D.team.sso ? "OIDC SSO" : "本机令牌"}</b></div>
      </div>
      <div class="dsec"><h4>通知偏好</h4>
        <div class="kv"><span>预算预警</span><b><span class="sw on"><i></i></span></b></div>
        <div class="kv"><span>周报邮件</span><b><span class="sw on"><i></i></span></b></div>
        <div class="kv"><span>异常会话</span><b><span class="sw"><i></i></span></b></div>
      </div>
      <button class="btn primary" style="width:100%;justify-content:center" data-act="save-profile">保存修改</button>
      <div class="dsec" style="margin-top:18px">
        <div class="kv"><span>当前设备</span><b>Windows · 本机</b></div>
        <button class="btn" style="width:100%;justify-content:center;margin-top:10px" data-act="switch-account">切换账号</button>
        <button class="btn danger" style="width:100%;justify-content:center;margin-top:8px" data-act="logout">退出登录</button>
      </div>`;
  }

  if (type === 'invite') {
    title.textContent = '邀请成员';
    sub.textContent = '发送邀请到邮箱，默认角色为成员';
    html = `
      <div class="dsec"><h4>邮箱</h4><div class="input" style="width:100%"><input id="f-mail" placeholder="name@company.com" style="width:100%"></div></div>
      <div class="dsec"><h4>角色</h4><div class="select" style="width:100%;justify-content:space-between">成员 ${icon('down',11)}</div></div>
      <div class="dsec"><h4>团队</h4><div class="select" style="width:100%;justify-content:space-between">后端 ${icon('down',11)}</div></div>
      <div class="dsec"><h4>日限额</h4><div class="input" style="width:100%"><input value="$80 / 日" style="width:100%"></div></div>
      <button class="btn primary" style="width:100%;justify-content:center" data-act="save-invite">发送邀请</button>`;
  }

  if (type === 'new-policy' || type === 'policy') {
    const p = type === 'policy' ? state.policies[+id] : null;
    title.textContent = p ? '编辑策略' : '新建策略';
    sub.textContent = p ? p.scope : '组织级规则 · 成员不可覆盖';
    html = `
      <div class="dsec"><h4>名称</h4><div class="input" style="width:100%"><input id="f-pname" value="${p?p.n:''}" placeholder="例如：禁止使用未备案模型" style="width:100%"></div></div>
      <div class="dsec"><h4>说明</h4><div class="input" style="width:100%;height:64px;align-items:flex-start;padding-top:8px"><input value="${p?p.d:''}" placeholder="这条规则要阻止什么" style="width:100%"></div></div>
      <div class="dsec"><h4>作用范围</h4><div class="select" style="width:100%;justify-content:space-between">全团队 ${icon('down',11)}</div></div>
      <div class="dsec"><h4>命中动作</h4>
        <div class="kv"><span>阻断请求</span><b><span class="sw on"><i></i></span></b></div>
        <div class="kv"><span>写审计日志</span><b><span class="sw on"><i></i></span></b></div>
        <div class="kv"><span>通知管理员</span><b><span class="sw on"><i></i></span></b></div>
      </div>
      <button class="btn primary" style="width:100%;justify-content:center" data-act="save-policy">${p?'保存修改':'创建并生效'}</button>`;
  }

  body.innerHTML = html || '<div class="muted">暂无内容</div>';
  $('#scrim').classList.add('on');
  $('#drawer').classList.add('on');
  $$('#drawerBody > *').forEach((el,k) => {
    el.style.animation = 'none'; void el.offsetWidth;
    el.style.animation = `enter .4s cubic-bezier(.22,1,.36,1) ${k*40}ms both`;
  });
  body.scrollTop = 0;
}

function closeDrawer() {
  $('#scrim').classList.remove('on');
  $('#drawer').classList.remove('on');
}

state.wizard = 1;
function wizardNext() { state.wizard = Math.min(3, state.wizard + 1); openDrawer('wizard'); }
function wizardPrev() { state.wizard = Math.max(1, state.wizard - 1); openDrawer('wizard'); }

/* ---------------- 顶栏 ---------------- */
function syncRangeInd() {
  const seg = $('#rangeSeg');
  if (!seg) return;
  const on = seg.querySelector('button.on');
  const ind = $('#rangeInd');
  if (!on || !ind) return;
  ind.style.width = on.offsetWidth + 'px';
  ind.style.transform = `translateX(${on.offsetLeft}px)`;
}

$('#refreshBtn')?.addEventListener('click', () => {
  toast('正在同步…');
  setTimeout(() => {
    const el = $('#stSync');
    if (el) el.textContent = '最后同步 ' + new Date().toTimeString().slice(0,5);
    toast('同步完成 · 新增 42 条用量记录');
  }, 900);
});

const sideToggle = $('#sideToggle');
if (sideToggle) sideToggle.addEventListener('click', () => {
  sideCollapsed = !sideCollapsed;
  applySideState();
  renderRailNav();
});

$('#bellBtn')?.addEventListener('click', () => gotoPage('budgets'));

const userWrap = $('#avatarBtn')?.closest('.user-wrap');
$('#avatarBtn')?.addEventListener('click', e => {
  e.stopPropagation();
  userWrap?.classList.toggle('open');
});
$$('#userMenu .um-item').forEach(b => b.addEventListener('click', () => {
  userWrap?.classList.remove('open');
  const act = b.dataset.act;
  if (act === 'profile') openDrawer('profile');
  else if (act === 'switch') location.href = 'login.html?switch=1';
  else if (act === 'logout') location.href = 'login.html?logout=1';
}));
document.addEventListener('click', () => userWrap?.classList.remove('open'));

const moreBtn = $('#moreBtn');
const moreMenu = $('#moreMenu');
if (moreBtn && moreMenu) {
  moreBtn.addEventListener('click', e => {
    e.stopPropagation();
    moreBtn.closest('.more-wrap').classList.toggle('open');
  });
  document.addEventListener('click', () => moreBtn.closest('.more-wrap').classList.remove('open'));
}
const menubtn = $('#menubtn');
if (menubtn) menubtn.addEventListener('click', () => {
  navMode = navMode === 'top' ? 'side' : 'top';
  if (navMode === 'top' && sideCollapsed) { sideCollapsed = false; applySideState(); renderRailNav(); }
  try { localStorage.setItem('meter.navmode', navMode); } catch (e) {}
  syncTopNav();
});

$('#drawer').addEventListener('click', e => {
  const act = e.target.closest('[data-act]');
  if (act) doAction(act.dataset.act, act);
});

$('#drawerBack').addEventListener('click', closeDrawer);
$('#drawerClose').addEventListener('click', closeDrawer);
$('#scrim').addEventListener('click', closeDrawer);

/* 抽屉侧滑返回 */
let dsx = 0, dsy = 0, ddrag = false;
$('#drawer').addEventListener('pointerdown', e => {
  if (e.clientX > window.innerWidth - 560 + 60) return;
  dsx = e.clientX; dsy = e.clientY; ddrag = true;
});
window.addEventListener('pointermove', e => {
  if (!ddrag) return;
  if (e.clientX - dsx > 55 && Math.abs(e.clientY - dsy) < 50) { closeDrawer(); ddrag = false; }
});
window.addEventListener('pointerup', () => ddrag = false);

/* 底部导航点击 */
$('#side')?.addEventListener('click', e => {
  const b = e.target.closest('[data-page]');
  if (b) gotoPage(b.dataset.page);
});

/* ---------------- 命令面板 ---------------- */
let omniIdx = 0, omniItems = [];
function openOmni() {
  $('#omni').classList.add('on');
  const inp = $('#omniInput');
  inp.value = '';
  inp.focus();
  renderOmni('');
}
function closeOmni() { $('#omni').classList.remove('on'); }
function renderOmni(q) {
  q = q.toLowerCase();
  const navs = NAV.flatMap(g => g.items).filter(i => !q || i.n.toLowerCase().includes(q));
  const mems = D.members.filter(m => q && m.n.includes(q)).slice(0, 4);
  const projs = D.projects.filter(p => q && p.n.includes(q)).slice(0, 4);
  let html = '';
  if (navs.length) {
    html += `<div class="omni-g">页面</div>` + navs.map(i => `
      <div class="omni-i" data-go="${i.id}">${icon(i.ic,14)}<span>${i.n}</span><span class="kbd">${i.id}</span></div>`).join('');
  }
  if (mems.length) {
    html += `<div class="omni-g">成员</div>` + mems.map(m => `
      <div class="omni-i" data-member="${m.n}">${icon('users',14)}<span>${m.n}</span><span class="muted" style="font-size:10px">${money(m.v)}</span></div>`).join('');
  }
  if (projs.length) {
    html += `<div class="omni-g">项目</div>` + projs.map(p => `
      <div class="omni-i" data-project="${p.n}">${icon('grid',14)}<span>${p.n}</span><span class="muted" style="font-size:10px">${money(p.v)}</span></div>`).join('');
  }
  omniItems = [...$('#omniList').querySelectorAll('.omni-i')];
  $('#omniList').innerHTML = html || `<div class="omni-g">没有匹配项</div>`;
  omniItems = [...$('#omniList').querySelectorAll('.omni-i')];
  omniIdx = 0;
  omniItems.forEach((el,i) => el.classList.toggle('on', i === 0));
}
$('#omniBtn').addEventListener('click', openOmni);
$('#omniBg').addEventListener('click', closeOmni);
$('#omniInput').addEventListener('input', e => renderOmni(e.target.value));
$('#omniList').addEventListener('click', e => {
  const el = e.target.closest('.omni-i');
  if (!el) return;
  closeOmni();
  if (el.dataset.go) gotoPage(el.dataset.go);
  if (el.dataset.member) openDrawer('member', el.dataset.member);
  if (el.dataset.project) openDrawer('project', el.dataset.project);
});

/* ---------------- 键盘 ---------------- */
document.addEventListener('keydown', e => {
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'b' && $('#sideToggle')) {
    e.preventDefault();
    sideCollapsed = !sideCollapsed;
    applySideState();
    renderRailNav();
    return;
  }
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
    e.preventDefault();
    $('#omni').classList.contains('on') ? closeOmni() : openOmni();
    return;
  }
  if (e.key === 'Escape') {
    closeOmni();
    closeDrawer();
    return;
  }
  if ($('#omni').classList.contains('on')) {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      omniItems.forEach(x => x.classList.remove('on'));
      omniIdx = (omniIdx + (e.key === 'ArrowDown' ? 1 : -1) + omniItems.length) % Math.max(1, omniItems.length);
      omniItems[omniIdx]?.classList.add('on');
      omniItems[omniIdx]?.scrollIntoView({ block: 'nearest' });
    }
    if (e.key === 'Enter') {
      const el = omniItems[omniIdx];
      if (!el) return;
      closeOmni();
      if (el.dataset.go) gotoPage(el.dataset.go);
      if (el.dataset.member) openDrawer('member', el.dataset.member);
      if (el.dataset.project) openDrawer('project', el.dataset.project);
    }
    return;
  }
  if (e.key === 'r' && !e.metaKey && !e.ctrlKey && !/INPUT|TEXTAREA/.test(document.activeElement.tagName)) {
    $('#refreshBtn').click();
  }
});

/* ---------------- 外壳键盘 ---------------- */
document.addEventListener('keydown', e => {
  if (/INPUT|TEXTAREA/.test(document.activeElement.tagName)) return;
  const shell = document.body.dataset.shell;
  if (shell === 'deck' && (e.key === '[' || e.key === ']')) {
    const cur = navGroupOf(state.page);
    const idx = cur.items.findIndex(i => i.id === state.page);
    const n = (idx + (e.key === ']' ? 1 : -1) + cur.items.length) % cur.items.length;
    gotoPage(cur.items[n].id);
  }
  if (shell === 'command' && /^[1-6]$/.test(e.key)) {
    const quick = ['overview','usage','optimize','budgets','reconcile','connectors'];
    gotoPage(quick[+e.key - 1]);
  }
});

/* ---------------- 下拉刷新 ---------------- */
let ps = 0, pulling = false, ready = false;
main.addEventListener('pointerdown', e => {
  if (main.scrollTop <= 0) { pulling = true; ps = e.clientY; }
});
main.addEventListener('pointermove', e => {
  if (!pulling) return;
  const d = e.clientY - ps;
  if (d > 10) {
    $('#pull').classList.add('on');
    ready = d > 60;
    $('#pullTxt').textContent = ready ? '松开刷新' : '下拉刷新';
  }
});
main.addEventListener('pointerup', () => {
  if (!pulling) return;
  pulling = false;
  if (ready) {
    $('#pull').classList.add('spin');
    $('#pullTxt').textContent = '同步中…';
    setTimeout(() => {
      $('#pull').classList.remove('spin');
      $('#pull').classList.remove('on');
      $('#stSync').textContent = '最后同步 ' + new Date().toTimeString().slice(0,5);
      toast('已同步 · 新增 42 条用量记录');
    }, 900);
  } else {
    $('#pull').classList.remove('on');
  }
  ready = false;
});

/* ---------------- toast ---------------- */
let toastTimer;
function toast(txt) {
  $('#toastTxt').textContent = txt;
  $('#toast').classList.add('on');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => $('#toast').classList.remove('on'), 2200);
}

/* ---------------- 品牌主题 ---------------- */
const THEMES = {
  paper: { name: 'Paper · 纯白印刷', bg: '#FFFFFF' },
  frost: { name: 'Frost · 灰底白卡', bg: '#F4F5F7' },
  grid:  { name: 'Grid · 网格工程', bg: '#FFFFFF' }
};
function applyTheme(t, silent) {
  if (!THEMES[t]) t = 'paper';
  document.documentElement.dataset.theme = t;
  // 同步窗口标题栏（Edge --app 的标题栏跟随 theme-color），避免与页面底色割裂
  const meta = document.querySelector('meta[name="theme-color"]');
  if (meta) meta.setAttribute('content', THEMES[t].bg);
  $$('#themeSw button').forEach(b => b.classList.toggle('on', b.dataset.theme === t));
  try { localStorage.setItem('meter.theme', t); } catch (e) {}
  if (!silent) toast('品牌主题：' + THEMES[t].name);
}
function initTheme() {
  const q = new URLSearchParams(location.search).get('theme');
  let t = q;
  if (!t) { try { t = localStorage.getItem('meter.theme'); } catch (e) {} }
  applyTheme(t || 'paper', true);
  $$('#themeSw button').forEach(b => b.addEventListener('click', () => applyTheme(b.dataset.theme)));
}

/* ---------------- 初始化 ---------------- */
function initClock() {
  const now = new Date();
  $('#stClock').textContent = now.toTimeString().slice(0,5);
}
initClock();
setInterval(initClock, 30000);

window.addEventListener('hashchange', () => {
  const id = location.hash.replace('#','');
  if (pages[id] && id !== state.page) { state.page = id; render(true); }
});

const start = location.hash.replace('#','');
if (pages[start]) state.page = start;
initTheme();
if (IS_PANEL) { document.body.classList.add('is-panel'); state.page = 'panel'; }
render(false);
syncRangeInd();
window.addEventListener('resize', syncRangeInd);
fetch('/api/me').then(r => r.ok ? r.json() : null).then(m => { if (m && m.role) { ROLE = m.role; D.role = m.role; if (!allowed(state.page)) { state.page = 'overview'; } render(false); } }).catch(() => {});

/* ---------------- 无边框窗口控制 ----------------
   仅在 Wails 桥接可用时启用应用内 最小化/最大化/关闭；
   serve/浏览器模式下保持隐藏，由原生窗口栏承担。
   wails 的 window.go 绑定（window.go.main.App）异步注入，需轮询等待。 */
(function initWinbar() {
  let tries = 0;
  const timer = setInterval(() => {
    tries++;
    const bridge = window.go && window.go.main && window.go.main.App;
    if (bridge) {
      clearInterval(timer);
      document.body.dataset.wails = '1';
      const on = (id, fn) => { const el = $(id); if (el) el.addEventListener('click', fn); };
      on('#winMin',   () => bridge.WinMinimise());
      on('#winMax',   () => bridge.WinMaximise());
      on('#winClose', () => bridge.WinClose());
    } else if (tries > 50) { // 10 秒仍无桥接（serve/浏览器模式）放弃
      clearInterval(timer);
    }
  }, 200);
})();