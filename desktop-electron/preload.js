// 把 Electron 窗口/设置能力以 window.go.main.App 的形式暴露给前端，
// 复用现有 console.js 里既有的 Wails 桥接调用（WinMinimise/WinMaximise/WinClose/DesktopSettings/SetBackgroundRunning）。
const { contextBridge, ipcRenderer } = require('electron');

contextBridge.exposeInMainWorld('go', {
  main: {
    App: {
      WinMinimise: () => ipcRenderer.invoke('win:minimize'),
      WinMaximise: () => ipcRenderer.invoke('win:maximize'),
      WinClose: () => ipcRenderer.invoke('win:close'),
      DesktopSettings: () => ipcRenderer.invoke('settings:get'),
      SetBackgroundRunning: (v) => ipcRenderer.invoke('settings:set', v),
      OpenPanel: () => ipcRenderer.invoke('panel:open'),
      OpenMain: () => ipcRenderer.invoke('win:showmain'),
    },
  },
});
contextBridge.exposeInMainWorld('cgOpenMain', () => ipcRenderer.invoke('win:showmain'));
