; Xhin GoAmpp installer (Inno Setup 6).
;
; Build from the repo root after xhingoampp.exe exists:
;   iscc /DAppVersion=0.6.4 installer\xhingoampp.iss
; Output lands in dist\xhingoampp-setup-<version>.exe.
;
; Installs to C:\xhingoampp: the short path matches the XAMPP / Laragon
; convention and keeps deep project paths under MAX_PATH. Writing to the
; drive root needs admin once; the install dir is then made writable for
; users so goampp itself runs unelevated (it writes config.json, bin\,
; downloads\, conf\, www\ ... next to the exe).

#ifndef AppVersion
  #define AppVersion "0.0.0"
#endif

[Setup]
AppId={{5C4CFAD2-04E7-4C51-B90B-2A5F321D91DA}
AppName=Xhin GoAmpp
AppVersion={#AppVersion}
AppVerName=Xhin GoAmpp {#AppVersion}
AppPublisher=djbase667
AppPublisherURL=https://github.com/djbase667/xhin-goampp
AppSupportURL=https://github.com/djbase667/xhin-goampp/issues
AppUpdatesURL=https://github.com/djbase667/xhin-goampp/releases
VersionInfoVersion={#AppVersion}
SourceDir=..
OutputDir=dist
OutputBaseFilename=xhingoampp-setup-{#AppVersion}
DefaultDirName={sd}\xhingoampp
DefaultGroupName=Xhin GoAmpp
DisableProgramGroupPage=yes
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
SetupIconFile=assets\logo.ico
UninstallDisplayIcon={app}\xhingoampp.exe
WizardStyle=modern
Compression=lzma2/max
SolidCompression=yes
; force: an update started from Xhin GoAmpp may find it still exiting.
CloseApplications=force

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"

[Dirs]
; The whole tree must be user-writable: config.json lives in the root.
Name: "{app}"; Permissions: users-modify
Name: "{app}\bin"; Permissions: users-modify
Name: "{app}\downloads"; Permissions: users-modify
Name: "{app}\tmp"; Permissions: users-modify
Name: "{app}\logs"; Permissions: users-modify
Name: "{app}\conf"; Permissions: users-modify
Name: "{app}\www"; Permissions: users-modify

[Files]
; The icon, logos and manifest are compiled into xhingoampp.exe.
Source: "xhingoampp.exe"; DestDir: "{app}"; Flags: ignoreversion
; VC++ runtime seeded into PostgreSQL's bin\ by its post-install hook.
Source: "runtime\*.dll"; DestDir: "{app}\runtime"; Flags: ignoreversion

[InstallDelete]
; Leftovers from releases that shipped these next to the exe.
Type: files; Name: "{app}\xhingoampp.exe.manifest"
Type: files; Name: "{app}\logo.ico"
Type: files; Name: "{app}\logo.png"
Type: filesandordirs; Name: "{app}\assets"

[Icons]
Name: "{group}\Xhin GoAmpp"; Filename: "{app}\xhingoampp.exe"
Name: "{group}\{cm:UninstallProgram,Xhin GoAmpp}"; Filename: "{uninstallexe}"
Name: "{autodesktop}\Xhin GoAmpp"; Filename: "{app}\xhingoampp.exe"; Tasks: desktopicon

[Run]
; runasoriginaluser: don't leave the panel running elevated after setup.
Filename: "{app}\xhingoampp.exe"; Description: "{cm:LaunchProgram,Xhin GoAmpp}"; Flags: nowait postinstall skipifsilent runasoriginaluser
; A self-update runs this setup silently with /RELAUNCH=1 /FROM=<old version>:
; start Xhin GoAmpp again, as the signed-in user, not elevated.
Filename: "{app}\xhingoampp.exe"; Parameters: "{code:RelaunchParams}"; Flags: nowait runasoriginaluser; Check: RelaunchRequested

[UninstallDelete]
; Caches only. bin\, conf\ and www\ hold user data and are left in place.
Type: filesandordirs; Name: "{app}\downloads"
Type: filesandordirs; Name: "{app}\tmp"
; The Mesa software renderer the app installs on PCs without OpenGL 2.1.
Type: files; Name: "{app}\opengl32.dll"
Type: files; Name: "{app}\libgallium_wgl.dll"
Type: files; Name: "{app}\libglapi.dll"
Type: files; Name: "{app}\mesa-*.txt"
Type: files; Name: "{app}\vcruntime140.dll"
Type: files; Name: "{app}\vcruntime140_1.dll"
Type: files; Name: "{app}\msvcp140.dll"
; Left behind by a self-update.
Type: files; Name: "{app}\xhingoampp.exe.old"
Type: files; Name: "{app}\xhingoampp.exe.new"

[Code]
function RelaunchRequested: Boolean;
begin
  Result := WizardSilent and (ExpandConstant('{param:relaunch|0}') = '1');
end;

function RelaunchParams(Param: String): String;
begin
  Result := '';
  if ExpandConstant('{param:from|}') <> '' then
    Result := '--updated-from=' + ExpandConstant('{param:from|}');
end;
