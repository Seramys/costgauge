// CostGauge 自定义安装器 / 卸载器（Electron 壳 + 品牌化 Web UI）
const { app, BrowserWindow, ipcMain, dialog, shell } = require('electron');
const fs = require('fs');
const path = require('path');
const { spawn, execFile, execFileSync } = require('child_process');

let win = null;
const IS_PACKAGED = app.isPackaged;
const ARGS = process.argv.slice(1);
const ARGJOIN = process.argv.join(' ');
// 便携版解压后 execPath 是临时路径，原始 exe 名从 PORTABLE_EXECUTABLE_FILE 取；
// 双击 "Uninstall CostGauge.exe" 时无参数，靠文件名含 uninstall 判定卸载模式。
const EXEHINT = ((process.env.PORTABLE_EXECUTABLE_FILE || '') + ' ' + process.execPath + ' ' + ARGJOIN).toLowerCase();
const IS_UNINSTALL = ARGS.includes('--uninstall') || ARGJOIN.includes('--uninstall') || EXEHINT.includes('uninstall');
const IS_SILENT = ARGS.includes('--install-silent') || ARGJOIN.includes('--install-silent');

const PAYLOAD = process.env.CG_PAYLOAD || (IS_PACKAGED
  ? path.join(process.resourcesPath, 'payload')
  : path.join(__dirname, '..', 'desktop-electron', 'dist', 'win-unpacked'));

function createWin() {
  win = new BrowserWindow({
    width: 760, height: 540, frame: false, resizable: false, show: false,
    transparent: true, hasShadow: true, backgroundColor: '#00000000',
    icon: path.join(__dirname, '..', 'desktop-electron', 'appicon.ico'),
    webPreferences: { preload: path.join(__dirname, 'preload.js'), contextIsolation: true },
  });
  win.loadFile(path.join(__dirname, IS_UNINSTALL ? 'uninstall.html' : 'index.html'));
  win.once('ready-to-show', () => win.show());
}

function copyRec(src, dst) {
  const st = fs.statSync(src);
  if (st.isDirectory()) {
    fs.mkdirSync(dst, { recursive: true });
    for (const f of fs.readdirSync(src)) copyRec(path.join(src, f), path.join(dst, f));
  } else {
    fs.copyFileSync(src, dst);
  }
}

function reg(args) { try { execFileSync('C:\\Windows\\System32\\reg.exe', args); } catch (e) {} }

function writeAddRemove(dir, exe) {
  const base = 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\CostGauge';
  const uninstExe = path.join(dir, 'Uninstall CostGauge.exe');
  reg(['add', base, '/f']);
  reg(['add', base, '/v', 'DisplayName', '/t', 'REG_SZ', '/d', 'CostGauge', '/f']);
  reg(['add', base, '/v', 'DisplayVersion', '/t', 'REG_SZ', '/d', '0.4.1', '/f']);
  reg(['add', base, '/v', 'Publisher', '/t', 'REG_SZ', '/d', 'CostGauge', '/f']);
  reg(['add', base, '/v', 'InstallLocation', '/t', 'REG_SZ', '/d', dir, '/f']);
  reg(['add', base, '/v', 'DisplayIcon', '/t', 'REG_SZ', '/d', exe, '/f']);
  reg(['add', base, '/v', 'UninstallString', '/t', 'REG_SZ', '/d', '"' + uninstExe + '" --uninstall', '/f']);
  reg(['add', base, '/v', 'NoModify', '/t', 'REG_DWORD', '/d', '1', '/f']);
  reg(['add', base, '/v', 'NoRepair', '/t', 'REG_DWORD', '/d', '1', '/f']);
}

async function doInstall(opts, progressCb) {
  try {
    if (!fs.existsSync(PAYLOAD)) return { ok: false, error: '找不到安装包内容：' + PAYLOAD };
    fs.mkdirSync(opts.dir, { recursive: true });
    const top = fs.readdirSync(PAYLOAD);
    let done = 0;
    for (const f of top) { copyRec(path.join(PAYLOAD, f), path.join(opts.dir, f)); done++; progressCb(Math.round(done / top.length * 80)); }
    const exe = path.join(opts.dir, 'CostGauge.exe');
    // 复制自定义卸载器（便携版用原始 Setup.exe 路径；开发版用 execPath）
    try {
      const selfSrc = process.env.PORTABLE_EXECUTABLE_FILE || process.execPath;
      fs.copyFileSync(selfSrc, path.join(opts.dir, 'Uninstall CostGauge.exe'));
    } catch (e) {}
    if (opts.desktop) { try { shell.writeShortcutLink(path.join(app.getPath('desktop'), 'CostGauge.lnk'), 'create', { target: exe, icon: exe }); } catch (e) {} }
    try { shell.writeShortcutLink(path.join(app.getPath('appData'), 'Microsoft', 'Windows', 'Start Menu', 'Programs', 'CostGauge.lnk'), 'create', { target: exe, icon: exe }); } catch (e) {}
    if (opts.autostart) { reg(['add', 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run', '/v', 'CostGauge', '/t', 'REG_SZ', '/d', '"' + exe + '"', '/f']); }
    progressCb(90);
    writeAddRemove(opts.dir, exe);
    progressCb(100);
    return { ok: true, exe };
  } catch (err) { return { ok: false, error: String(err && err.message || err) }; }
}

async function doUninstall(dir, progressCb) {
  try {
    try { execFile('taskkill', ['/F', '/IM', 'CostGauge.exe']); } catch (e) {}
    progressCb(30);
    try { fs.rmSync(path.join(app.getPath('desktop'), 'CostGauge.lnk'), { force: true }); } catch (e) {}
    try { fs.rmSync(path.join(app.getPath('appData'), 'Microsoft', 'Windows', 'Start Menu', 'Programs', 'CostGauge.lnk'), { force: true }); } catch (e) {}
    progressCb(55);
    reg(['delete', 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run', '/v', 'CostGauge', '/f']);
    reg(['delete', 'HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\CostGauge', '/f']);
    progressCb(75);
    if (dir && fs.existsSync(dir)) {
      // 卸载器自身可能在目录里，先改名再删
      try { const self = path.join(dir, 'Uninstall CostGauge.exe'); if (fs.existsSync(self)) fs.rmSync(self, { force: true }); } catch (e) {}
      try { fs.rmSync(dir, { recursive: true, force: true }); } catch (e) {}
    }
    progressCb(100);
    return { ok: true };
  } catch (err) { return { ok: false, error: String(err && err.message || err) }; }
}

ipcMain.handle('choose-dir', async (e, def) => {
  const r = await dialog.showOpenDialog(win, { properties: ['openDirectory', 'createDirectory'], defaultPath: def });
  return r.canceled ? null : r.filePaths[0];
});
ipcMain.handle('install', (e, opts) => doInstall(opts, (p) => { try { win.webContents.send('progress', p); } catch (err) {} }));
ipcMain.handle('uninstall', (e, dir) => doUninstall(dir, (p) => { try { win.webContents.send('progress', p); } catch (err) {} }));
ipcMain.handle('launch', (e, exe) => { try { spawn(exe, [], { detached: true, cwd: path.dirname(exe) }).unref(); } catch (err) {} });
ipcMain.handle('win-close', () => { if (win) win.close(); });
ipcMain.handle('win-min', () => { if (win) win.minimize(); });
ipcMain.handle('default-dir', () => {
  try { if (fs.existsSync('D:\\')) return 'D:\\Program Files\\CostGauge'; } catch (e) {}
  try { if (fs.existsSync('E:\\')) return 'E:\\Program Files\\CostGauge'; } catch (e) {}
  return 'C:\\Program Files\\CostGauge';
});

function argVal(name) { const i = ARGS.indexOf(name); return i >= 0 ? ARGS[i + 1] : null; }

const __lock = app.requestSingleInstanceLock();
if (!__lock) { app.quit(); }
app.on('second-instance', () => { if (win) { if (win.isMinimized()) win.restore(); win.show(); win.focus(); } });

app.whenReady().then(async () => {
  if (!__lock) return;
  if (IS_SILENT) {
    const dir = argVal('--dir') || 'D:\\Program Files\\CostGauge';
    const r = await doInstall({ dir, desktop: ARGS.includes('--desktop'), autostart: ARGS.includes('--autostart') }, () => {});
    console.log('SILENT_RESULT ' + JSON.stringify(r));
    app.exit(r.ok ? 0 : 1);
    return;
  }
  createWin();
});
app.on('window-all-closed', () => app.quit());
