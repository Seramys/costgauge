; 默认安装到非 C 盘：优先 D:\Program Files\CostGauge，其次 E，否则系统盘
!macro preInit
  StrCpy $INSTDIR "D:\Program Files\CostGauge"
  ${IfNot} ${FileExists} "D:\*.*"
    ${If} ${FileExists} "E:\*.*"
      StrCpy $INSTDIR "E:\Program Files\CostGauge"
    ${Else}
      StrCpy $INSTDIR "$PROGRAMFILES64\CostGauge"
    ${EndIf}
  ${EndIf}
!macroend

; 开机自启（写入 HKCU Run）
!macro customInstall
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "CostGauge" "$INSTDIR\CostGauge.exe"
!macroend

!macro customUnInstall
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "CostGauge"
!macroend
