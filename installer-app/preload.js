const { contextBridge, ipcRenderer } = require('electron');
contextBridge.exposeInMainWorld('installer', {
  defaultDir: () => ipcRenderer.invoke('default-dir'),
  chooseDir: (def) => ipcRenderer.invoke('choose-dir', def),
  install: (opts) => ipcRenderer.invoke('install', opts),
  uninstall: (dir) => ipcRenderer.invoke('uninstall', dir),
  launch: (exe) => ipcRenderer.invoke('launch', exe),
  close: () => ipcRenderer.invoke('win-close'),
  minimize: () => ipcRenderer.invoke('win-min'),
  onProgress: (cb) => ipcRenderer.on('progress', (e, p) => cb(p)),
});
