; ReignHub Windows installer (Inno Setup 6)
; Invoked by scripts/build-windows-installer.py with preprocessor defines:
;   MyAppName, MyAppId, MyAppVersion, MyNumericVersion, MyArch,
;   MySourceDir, MyOutputDir, MyOutputBaseFilename, MySetupIcon

#ifndef MyAppName
  #define MyAppName "ReignHub"
#endif
#ifndef MyAppId
  #define MyAppId "dev.agenthub.nsgo"
#endif
#ifndef MyAppVersion
  #define MyAppVersion "1.0.0"
#endif
#ifndef MyNumericVersion
  #define MyNumericVersion "1.0.0.0"
#endif
#ifndef MyArch
  #define MyArch "x64"
#endif
#ifndef MySourceDir
  #error "MySourceDir must be defined"
#endif
#ifndef MyOutputDir
  #error "MyOutputDir must be defined"
#endif
#ifndef MyOutputBaseFilename
  #define MyOutputBaseFilename "reignhub-setup"
#endif
#ifndef MySetupIcon
  #error "MySetupIcon must be defined"
#endif

[Setup]
AppId={#MyAppId}
AppName={#MyAppName}
AppVersion={#MyAppVersion}
AppVerName={#MyAppName} {#MyAppVersion}
AppPublisher=ReignHub
AppPublisherURL=https://reignhub.app
AppSupportURL=https://github.com/monkeyWie/reignhub
AppUpdatesURL=https://github.com/monkeyWie/reignhub/releases
VersionInfoVersion={#MyNumericVersion}
VersionInfoTextVersion={#MyAppVersion}
VersionInfoProductName={#MyAppName}
VersionInfoProductVersion={#MyNumericVersion}
VersionInfoProductTextVersion={#MyAppVersion}
VersionInfoDescription={#MyAppName} Setup ({#MyArch})
DefaultDirName={localappdata}\Programs\{#MyAppName}
UsePreviousAppDir=yes
DisableProgramGroupPage=yes
PrivilegesRequired=lowest
OutputDir={#MyOutputDir}
OutputBaseFilename={#MyOutputBaseFilename}
SetupIconFile={#MySetupIcon}
UninstallDisplayIcon={app}\{#MyAppName}.exe
UninstallDisplayName={#MyAppName}
Compression=lzma2/ultra64
SolidCompression=yes
LZMANumBlockThreads=2
WizardStyle=modern
CloseApplications=yes
CloseApplicationsFilter=*.exe,*.dll
RestartApplications=no
ShowLanguageDialog=auto
#if MyArch == "arm64"
ArchitecturesAllowed=arm64
ArchitecturesInstallIn64BitMode=arm64
#elif VER >= 0x06030000
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
#else
ArchitecturesAllowed=x64
ArchitecturesInstallIn64BitMode=x64
#endif

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"
Name: "chinesesimplified"; MessagesFile: "compiler:Default.isl,ChineseSimplified.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#MySourceDir}\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{autoprograms}\{#MyAppName}"; Filename: "{app}\{#MyAppName}.exe"
Name: "{autodesktop}\{#MyAppName}"; Filename: "{app}\{#MyAppName}.exe"; Tasks: desktopicon

[Run]
Filename: "{app}\{#MyAppName}.exe"; Description: "{cm:LaunchProgram,{#StringChange(MyAppName, '&', '&&')}}"; Flags: nowait postinstall skipifsilent

[UninstallRun]
Filename: "{app}\{#MyAppName}.exe"; Parameters: "agent uninstall-skill"; RunOnceId: "ReignHubUninstallSkill"; Flags: runhidden waituntilterminated skipifdoesntexist
