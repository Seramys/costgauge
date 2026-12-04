const vscode = require('vscode');
const cp = require('child_process');
const path = require('path');
const fs = require('fs');

let statusBar;
let output;
let timer;
let provider;

function activate(context) {
  output = vscode.window.createOutputChannel('Meter');
  statusBar = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Right, 100);
  statusBar.command = 'meter.openDashboard';
  statusBar.text = '$(pulse) Meter';
  statusBar.tooltip = 'Meter · 正在读取本地用量';
  statusBar.show();
  context.subscriptions.push(statusBar, output);

  provider = new MeterViewProvider();
  context.subscriptions.push(
    vscode.window.registerWebviewViewProvider('meter.sidebar', provider),
    vscode.commands.registerCommand('meter.refresh', () => refreshAll(true)),
    vscode.commands.registerCommand('meter.scan', () => scan()),
    vscode.commands.registerCommand('meter.openDashboard', () => openDashboard()),
    vscode.commands.registerCommand('meter.guardInstall', () => guardInstall())
  );

  refreshAll(false);
  schedule();
  context.subscriptions.push(
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration('meter.refreshSeconds')) schedule();
      if (e.affectsConfiguration('meter.period')) provider.refresh();
    })
  );
}

function deactivate() {
  if (timer) clearInterval(timer);
}

function schedule() {
  if (timer) clearInterval(timer);
  const sec = Number(vscode.workspace.getConfiguration('meter').get('refreshSeconds') || 0);
  if (sec > 0) {
    timer = setInterval(() => refreshAll(false), Math.max(10, sec) * 1000);
  }
}

function period() {
  return vscode.workspace.getConfiguration('meter').get('period') || 'month';
}

function binary() {
  const configured = vscode.workspace.getConfiguration('meter').get('binaryPath');
  const def = process.platform === 'win32' ? 'meter.exe' : 'meter';
  const bin = configured && configured !== 'meter' ? configured : def;
  if (bin !== def && fs.existsSync(bin)) return bin;
  if (bin === def) return bin;
  return def;
}

function workspaceRoot() {
  return vscode.workspace.workspaceFolders && vscode.workspace.workspaceFolders[0]
    ? vscode.workspace.workspaceFolders[0].uri.fsPath
    : undefined;
}

function run(args, timeout) {
  return new Promise((resolve, reject) => {
    let bin = binary();
    const ws = workspaceRoot();
    if (ws) {
      const candidates = [
        path.join(ws, 'bin', process.platform === 'win32' ? 'meter.exe' : 'meter'),
        path.join(ws, 'meter.exe'),
        path.join(ws, 'meter')
      ];
      for (const c of candidates) {
        if (fs.existsSync(c)) { bin = c; break; }
      }
    }
    cp.execFile(
      bin,
      args,
      { maxBuffer: 32 * 1024 * 1024, timeout: timeout || 30000, windowsHide: true, cwd: ws },
      (err, stdout, stderr) => {
        if (err) {
          reject(new Error((stderr || err.message || '').toString().trim()));
          return;
        }
        resolve(stdout.toString());
      }
    );
  });
}

async function refreshAll(notify) {
  try {
    const raw = await run(['today', '--json']);
    const d = JSON.parse(raw);
    const s = d.summary || {};
    const cost = s.costUsd || 0;
    const calls = s.calls || 0;
    statusBar.text = '$(pulse) ' + money(cost);
    statusBar.tooltip = 'Meter 今日 ' + money(cost) + ' · ' + calls + ' 次调用\n点击打开仪表盘';
    provider.refresh();
    if (notify) vscode.window.showInformationMessage('Meter 已刷新：今日 ' + money(cost));
  } catch (e) {
    statusBar.text = '$(warning) Meter';
    statusBar.tooltip = 'Meter 未就绪：' + e.message + '\n点击查看仪表盘';
    if (notify) vscode.window.showErrorMessage('Meter 读取失败：' + e.message);
  }
}

async function scan() {
  try {
    const out = await run(['scan'], 120000);
    output.appendLine(out);
    output.show(true);
    vscode.window.showInformationMessage('Meter 扫描完成');
    refreshAll(false);
  } catch (e) {
    vscode.window.showErrorMessage('Meter 扫描失败：' + e.message);
  }
}

async function guardInstall() {
  try {
    const out = await run(['guard', 'install']);
    output.appendLine(out);
    vscode.window.showInformationMessage('Meter Guard 已安装（Claude Code hooks）');
  } catch (e) {
    vscode.window.showErrorMessage('Guard 安装失败：' + e.message);
  }
}

async function openDashboard() {
  const panel = vscode.window.createWebviewPanel(
    'meter.dashboard',
    'Meter 仪表盘',
    vscode.ViewColumn.One,
    { enableScripts: false }
  );
  panel.webview.html = loadingHtml();
  try {
    const [rep, sess] = await Promise.all([
      run(['report', '--period', period(), '--format', 'json']),
      run(['sessions', '--period', period(), '--top', '10', '--json']).catch(() => '[]')
    ]);
    panel.webview.html = renderReport(JSON.parse(rep), JSON.parse(sess || '[]'));
  } catch (e) {
    panel.webview.html = errorHtml(e.message);
  }
}

class MeterViewProvider {
  constructor() {
    this.view = null;
    this.seq = 0;
  }

  resolveWebviewView(view) {
    this.view = view;
    view.webview.options = { enableScripts: false };
    view.webview.html = loadingHtml();
    view.onDidChangeVisibility(() => {
      if (view.visible) this.refresh();
    });
    this.refresh();
  }

  async refresh() {
    if (!this.view) return;
    const seq = ++this.seq;
    try {
      const [rep, sess] = await Promise.all([
        run(['report', '--period', period(), '--format', 'json']),
        run(['sessions', '--period', period(), '--top', '6', '--json']).catch(() => '[]')
      ]);
      if (seq !== this.seq || !this.view) return;
      this.view.webview.html = renderReport(JSON.parse(rep), JSON.parse(sess || '[]'));
    } catch (e) {
      if (seq !== this.seq || !this.view) return;
      this.view.webview.html = errorHtml(e.message);
    }
  }
}

function money(v) {
  const n = Number(v || 0);
  if (n >= 1000) return '$' + n.toFixed(0).replace(/\B(?=(\d{3})+(?!\d))/g, ',');
  return '$' + n.toFixed(2);
}

function esc(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function shell(inner) {
  return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<style>
  body{font-family:var(--vscode-font-family);font-size:12px;line-height:1.45;color:var(--vscode-foreground);background:transparent;padding:10px}
  h1{font-size:15px;font-weight:600;letter-spacing:-.02em;margin:2px 0 2px}
  .muted{color:var(--vscode-descriptionForeground)}
  .kpis{display:grid;grid-template-columns:1fr 1fr;border:1px solid var(--vscode-panel-border);border-radius:4px;overflow:hidden;margin:10px 0}
  .kpi{padding:8px 9px;border-right:1px solid var(--vscode-panel-border);border-bottom:1px solid var(--vscode-panel-border)}
  .kpi:nth-child(2n){border-right:0}.kpi:nth-child(n+3){border-bottom:0}
  .kpi .k{font-size:9.5px;color:var(--vscode-descriptionForeground)}
  .kpi .v{font-size:17px;font-weight:600;margin-top:2px}
  table{width:100%;border-collapse:collapse;font-size:11px;margin-top:2px}
  th{text-align:left;font-size:9px;text-transform:uppercase;letter-spacing:.06em;color:var(--vscode-descriptionForeground);padding:5px 4px;border-bottom:1px solid var(--vscode-panel-border)}
  td{padding:5px 4px;border-bottom:1px solid var(--vscode-panel-border);vertical-align:top}
  td.r,th.r{text-align:right}
  .bar{height:3px;background:var(--vscode-panel-border);border-radius:2px;margin-top:3px;overflow:hidden}
  .bar i{display:block;height:100%;background:var(--vscode-textLink-foreground);opacity:.7}
  .hint{font-size:10px;color:var(--vscode-descriptionForeground);margin-top:10px;line-height:1.5}
  .err{border:1px solid var(--vscode-inputValidation-errorBorder);padding:8px;border-radius:4px;color:var(--vscode-errorForeground);font-size:11px;white-space:pre-wrap}
  .row{display:flex;justify-content:space-between;gap:8px;padding:4px 0;border-bottom:1px solid var(--vscode-panel-border)}
</style></head><body>${inner}</body></html>`;
}

function loadingHtml() {
  return shell('<h1>Meter</h1><div class="muted">正在读取本地用量…</div>');
}

function errorHtml(msg) {
  return shell(
    '<h1>Meter</h1><div class="err">' + esc(msg) +
    '</div><div class="hint">确认已构建 meter，并在设置 meter.binaryPath 指向它；或在项目 bin/ 下放置 meter.exe。完成后运行 “Meter: 刷新用量”。</div>'
  );
}

function renderReport(d, sessions) {
  const s = d.summary || {};
  const rows = d.rows || [];
  const cost = s.costUsd || 0;
  const calls = s.calls || 0;
  const sess = s.sessions || 0;
  const cache = s.cacheHit || 0;
  const top = rows.slice().sort((a, b) => (b.costUsd || 0) - (a.costUsd || 0)).slice(0, 8);
  const total = top.reduce((x, r) => x + (r.costUsd || 0), 0) || 1;

  const projectRows = top
    .map(
      (r) =>
        '<tr><td>' + esc(r.name) + '<div class="bar"><i style="width:' +
        Math.min(100, (r.costUsd || 0) / total * 100) + '%"></i></div></td>' +
        '<td class="r">' + money(r.costUsd) + '</td>' +
        '<td class="r">' + Number(r.share || 0).toFixed(0) + '%</td></tr>'
    )
    .join('');

  const sessionRows = (sessions || [])
    .slice(0, 6)
    .map(
      (x) =>
        '<tr><td>' + esc(x.project) + '</td><td class="r">' + money(x.costUsd) + '</td></tr>'
    )
    .join('');

  return shell(
    '<h1>AI 成本 · ' + esc(d.period || period()) + '</h1>' +
    '<div class="muted">只读元数据 · 不含会话内容</div>' +
    '<div class="kpis">' +
    '<div class="kpi"><div class="k">支出</div><div class="v">' + money(cost) + '</div></div>' +
    '<div class="kpi"><div class="k">调用</div><div class="v">' + calls + '</div></div>' +
    '<div class="kpi"><div class="k">会话</div><div class="v">' + sess + '</div></div>' +
    '<div class="kpi"><div class="k">缓存命中</div><div class="v">' + Number(cache).toFixed(0) + '%</div></div>' +
    '</div>' +
    '<div style="font-size:10px;letter-spacing:.08em;text-transform:uppercase;color:var(--vscode-descriptionForeground)">' +
    esc(byLabel(d.by)) + '</div>' +
    '<table><thead><tr><th>名称</th><th class="r">成本</th><th class="r">占比</th></tr></thead><tbody>' +
    projectRows +
    '</tbody></table>' +
    (sessionRows
      ? '<div style="font-size:10px;letter-spacing:.08em;text-transform:uppercase;color:var(--vscode-descriptionForeground);margin-top:12px">最贵会话</div>' +
        '<table><tbody>' + sessionRows + '</tbody></table>'
      : '') +
    '<div class="hint">数据来自本机 Agent 的用量元数据。运行 “Meter: 刷新用量” 更新；“Meter: 打开仪表盘” 看完整报表。</div>'
  );
}

function byLabel(by) {
  switch (by) {
    case 'model':
      return '模型';
    case 'tool':
      return '工具';
    case 'category':
      return '任务';
    default:
      return '项目';
  }
}

module.exports = { activate, deactivate };