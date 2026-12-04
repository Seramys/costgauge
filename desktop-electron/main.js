// CostGauge Electron 外壳：真多窗口（主窗口 + 独立托盘面板窗口）。
// 复用 Go 后端（meter-desktop.exe --backend，提供 /api 与静态前端）与现有前端。
const { app, BrowserWindow, Tray, Menu, nativeImage, ipcMain, screen } = require('electron');
const { spawn } = require('child_process');
const path = require('path');
const fs = require('fs');

let mainWin = null, panelWin = null, tray = null, backend = null, baseUrl = null;
let background = true; // 关闭时后台运行（隐藏到托盘）

function backendExe() {
  return process.env.CG_BACKEND || path.join(__dirname, 'meter-desktop.exe');
}
function settingsPath() { return path.join(app.getPath('userData'), 'settings.json'); }
function loadSettings() { try { const s = JSON.parse(fs.readFileSync(settingsPath())); background = s.background !== false; } catch (e) {} }
function persist() { try { fs.writeFileSync(settingsPath(), JSON.stringify({ background })); } catch (e) {} }

function startBackend() {
  return new Promise((resolve, reject) => {
    const exe = backendExe();
    backend = spawn(exe, ['--backend'], { env: process.env, windowsHide: true });
    let buf = '';
    backend.stdout.on('data', (d) => {
      buf += d.toString();
      const m = buf.match(/CG_PORT=(\d+)/);
      if (m && !baseUrl) { baseUrl = 'http://127.0.0.1:' + m[1]; resolve(baseUrl); }
    });
    backend.stderr.on('data', () => {});
    backend.on('exit', (c) => { if (!baseUrl) reject(new Error('backend exited ' + c)); });
    setTimeout(() => { if (!baseUrl) reject(new Error('backend timeout')); }, 20000);
  });
}

const icoPath = () => path.join(__dirname, 'appicon.ico');

const DESIGN_W = 1440; // 设计基准宽度：整页按 窗口宽/1440 等比缩放，任何屏比例一致
function applyZoom() {
  if (!mainWin || mainWin.isDestroyed()) return;
  try {
    const w = mainWin.getContentSize()[0] || DESIGN_W;
    const z = Math.min(2, Math.max(0.3, w / DESIGN_W)); // 严格等比：窗口宽/1440
    mainWin.webContents.setZoomFactor(z);
  } catch (e) {}
}

function createMain() {
  mainWin = new BrowserWindow({
    width: 1440, height: 900, minWidth: 640, minHeight: 460,
    frame: false, backgroundColor: '#ffffff', show: false, icon: nativeImage.createFromPath(icoPath()),
    webPreferences: { preload: path.join(__dirname, 'preload.js'), contextIsolation: true },
  });
  mainWin.loadURL(baseUrl);
  mainWin.once('ready-to-show', () => { applyZoom(); mainWin.show(); });
  mainWin.webContents.on('did-finish-load', applyZoom);
  mainWin.on('resize', applyZoom);
  mainWin.on('close', (e) => {
    if (background && !app.isQuitting) { e.preventDefault(); mainWin.hide(); }
    else { app.isQuitting = true; }
  });
}

function showMain() {
  if (!mainWin || mainWin.isDestroyed()) createMain();
  if (panelWin && !panelWin.isDestroyed()) panelWin.hide();
  mainWin.show(); mainWin.focus(); mainWin.restore && mainWin.restore();
}

function createTray() {
  try { tray = new Tray(nativeImage.createFromPath(icoPath())); }
  catch (e) { console.error('tray icon failed', e); return; }
  tray.setToolTip('CostGauge · AI 成本治理');
  const menu = Menu.buildFromTemplate([
    { label: '打开主界面', click: showMain },
    { label: '隐藏到托盘', click: () => { if (mainWin && !mainWin.isDestroyed()) mainWin.hide(); } },
    { type: 'separator' },
    { label: '退出 CostGauge', click: () => { app.isQuitting = true; app.quit(); } },
  ]);
  tray.setContextMenu(menu);
  // 左键点击：Magpie 式弹出独立面板窗口（多窗口）
  tray.on('click', () => togglePanel());
}

function togglePanel() {
  if (panelWin && !panelWin.isDestroyed() && panelWin.isVisible()) { panelWin.hide(); return; }
  showPanel();
}
function showPanel() {
  if (!panelWin || panelWin.isDestroyed()) {
    panelWin = new BrowserWindow({
      width: 388, height: 580, frame: false, resizable: false, alwaysOnTop: true, skipTaskbar: true,
      show: false, backgroundColor: '#F6F6F3', icon: nativeImage.createFromPath(icoPath()),
      webPreferences: { preload: path.join(__dirname, 'preload.js'), contextIsolation: true },
    });
    panelWin.loadURL(baseUrl + '/?panel=1');
    panelWin.on('blur', () => { if (panelWin && !panelWin.isDestroyed() && !app.isQuitting) panelWin.hide(); });
    panelWin.on('close', (e) => { if (!app.isQuitting) { e.preventDefault(); if (panelWin && !panelWin.isDestroyed()) panelWin.hide(); } });
  }
  const d = screen.getPrimaryDisplay().workArea;
  panelWin.setPosition(d.x + d.width - 388 - 14, d.y + d.height - 580 - 14);
  panelWin.show(); panelWin.focus();
}

ipcMain.handle('win:minimize', () => { if (mainWin && !mainWin.isDestroyed()) mainWin.minimize(); });
ipcMain.handle('win:maximize', () => { if (!mainWin || mainWin.isDestroyed()) return; mainWin.isMaximized() ? mainWin.unmaximize() : mainWin.maximize(); });
ipcMain.handle('win:close', () => { if (mainWin && !mainWin.isDestroyed()) mainWin.close(); });
ipcMain.handle('settings:get', () => ({ background }));
ipcMain.handle('settings:set', (e, v) => { background = !!v; persist(); return true; });
ipcMain.handle('panel:open', () => { showPanel(); });
ipcMain.handle('win:showmain', () => { showMain(); });

app.whenReady().then(async () => {
  try { app.setAppUserModelId('com.costgauge.desktop'); } catch (e) {}
  loadSettings();
  try { await startBackend(); } catch (e) { console.error('backend start failed', e); }
  createMain();
  createTray();
});
app.on('window-all-closed', () => { if (app.isQuitting) { if (backend) try { backend.kill(); } catch (e) {} app.quit(); } });
app.on('before-quit', () => { try { if (backend) backend.kill(); } catch (e) {} });
