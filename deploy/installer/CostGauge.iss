[Setup]
AppName=CostGauge
AppVersion=0.4.1
AppVerName=CostGauge 0.4.1
AppPublisher=CostGauge
AppPublisherURL=https://github.com/Seramys/costgauge
AppSupportURL=https://github.com/Seramys/costgauge
DefaultDirName={code:GetDefaultDir}
DefaultGroupName=CostGauge
DisableProgramGroupPage=yes
OutputDir=output
OutputBaseFilename=CostGauge-Setup-0.4.1
SetupIconFile=assets\appicon.ico
UninstallDisplayIcon={app}\meter-desktop.exe
WizardImageFile=assets\wizard-large.bmp
WizardSmallImageFile=assets\wizard-small.bmp
WizardStyle=modern
Compression=lzma2
SolidCompression=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
ShowLanguageDialog=auto

[Languages]
Name: "cn"; MessagesFile: "compiler:Languages\ChineseSimplified.isl"
Name: "en"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "创建桌面快捷方式"; GroupDescription: "附加任务："
Name: "autostart"; Description: "开机自动启动（托盘常驻）"; GroupDescription: "附加任务："; Flags: unchecked

[Files]
Source: "dist\meter-desktop.exe"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{group}\CostGauge"; Filename: "{app}\meter-desktop.exe"
Name: "{group}\卸载 CostGauge"; Filename: "{uninstallexe}"
Name: "{autodesktop}\CostGauge"; Filename: "{app}\meter-desktop.exe"; Tasks: desktopicon

[Registry]
Root: HKCU; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "CostGauge"; ValueData: """{app}\meter-desktop.exe"""; Flags: uninsdeletevalue; Tasks: autostart

[Run]
Filename: "{app}\meter-desktop.exe"; Description: "立即启动 CostGauge"; Flags: nowait postinstall skipifsilent

[Code]
function GetDefaultDir(Param: String): String;
begin
  if DirExists('D:\') then
    Result := 'D:\Program Files\CostGauge'
  else if DirExists('E:\') then
    Result := 'E:\Program Files\CostGauge'
  else
    Result := ExpandConstant('{autopf}\CostGauge');
end;
