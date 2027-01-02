; Installer for the AIs@home node on Windows (Inno Setup 6): the agent as a per-machine
; service under its own virtual account, its data in %ProgramData%\AIsAtHome, and the tray
; icon (aisathome-tray.exe) started at every user's login. Built by build-installer.ps1, which
; passes:
;   /DAppVersion=<version> /DFileVersion=<n.n.n> /DNodeExe=<aisathome-node.exe>
;   /DTrayExe=<aisathome-tray.exe> /DOutDir=<dir>
;   [/DEngineDir=<folder with llama-server.exe and its DLLs> /DMuseEngineDir=<the same, Muse's>
;    /DCudaRuntimeDir=<the CUDA runtime DLLs both share> /DCudaRuntimeFiles=<their names, comma-separated>]
; Silent install: setup.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART. Silent uninstall:
; unins000.exe /VERYSILENT /SUPPRESSMSGBOXES, which keeps the data folder; add /PURGEDATA to
; delete it too. Setup exits with 10 when the files are installed but the service could not be
; set up or started (the log says why).
; Rollback: Setup keeps a copy of itself in {app}\installers (KeepInstaller), and the last one before it
; whose install set the service up and saw the agent answer; `aisathome-node rollback` (as
; administrator) runs that one silently (node/rollback). The folder is for administrators only.
;
; SPDX-License-Identifier: Apache-2.0

#ifndef AppVersion
  #error Define AppVersion: ISCC /DAppVersion=...
#endif
#ifndef NodeExe
  #error Define NodeExe, the path of the agent's executable: ISCC /DNodeExe=...
#endif
#ifndef TrayExe
  #error Define TrayExe, the path of the tray's executable: ISCC /DTrayExe=...
#endif
#ifndef FileVersion
  #define FileVersion "0.0.0"
#endif
#ifndef OutDir
  #define OutDir "."
#endif
#define TrayRunValue "AIs@home tray"

[Setup]
AppId={{5CA38A42-BDFD-4ADC-B507-2DC7D0B67B9F}
AppName=AIs@home node
AppVersion={#AppVersion}
AppVerName=AIs@home node {#AppVersion}
AppPublisher=AIs@home
AppPublisherURL=https://aisathome.org/
AppSupportURL=https://aisathome.org/
DefaultDirName={autopf}\AIsAtHome
DisableProgramGroupPage=yes
; Per machine: a service, Program Files and the data folder's permissions need administrator
; rights (one UAC prompt).
PrivilegesRequired=admin
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
OutputDir={#OutDir}
OutputBaseFilename=AIsAtHome-node-setup-{#AppVersion}
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
UninstallDisplayName=AIs@home node
UninstallDisplayIcon={app}\aisathome.ico
SetupIconFile=aisathome.ico
VersionInfoVersion={#FileVersion}
VersionInfoProductVersion={#FileVersion}
SetupLogging=yes
; One Setup at a time (an update and a rollback must not prune each other's kept installers).
SetupMutex=AIsAtHomeNodeSetup,Global\AIsAtHomeNodeSetup

[Files]
Source: "{#NodeExe}"; DestDir: "{app}"; DestName: "aisathome-node.exe"; Flags: ignoreversion
Source: "{#TrayExe}"; DestDir: "{app}"; DestName: "aisathome-tray.exe"; Flags: ignoreversion
Source: "aisathome.ico"; DestDir: "{app}"; Flags: ignoreversion
Source: "..\..\..\LICENSE"; DestDir: "{app}"; DestName: "LICENSE.txt"; Flags: ignoreversion
Source: "THIRD_PARTY_NOTICES.md"; DestDir: "{app}"; Flags: ignoreversion
; The engines: pinned upstream llama.cpp releases (llama-server.exe, its DLLs and the CUDA
; runtime), unpacked by fetch-llama; release builds pass EngineDir and MuseEngineDir, CI's installer
; test does not. One folder per engine: {app}\engine is the default model family's, {app}\engine-<family>
; another family's (node.Layout.EngineProgramFor); the agent runs the one of the family node.json names.
; Another backend's engine goes in a folder of its own beside these.
; Both CUDA engines pin the same CUDA runtime zip (cudart, cuBLAS; build-installer.ps1 checks it):
; its files are left out of each engine's entry and come from the one CudaRuntimeDir, which both
; engine folders get. Setup stores a source file that several entries name only once, so the
; installer carries the runtime once, and each engine folder still has it beside llama-server.exe.
#ifdef EngineDir
  #ifndef CudaRuntimeDir
    #error Define CudaRuntimeDir and CudaRuntimeFiles with EngineDir (build-installer.ps1 does)
  #endif
Source: "{#EngineDir}\*"; Excludes: "{#CudaRuntimeFiles}"; DestDir: "{app}\engine"; Flags: ignoreversion recursesubdirs createallsubdirs
Source: "{#CudaRuntimeDir}\*"; DestDir: "{app}\engine"; Flags: ignoreversion
#endif
; The Muse model family's engine (fetch-llama -build muse-windows-cuda: llama.cpp b13681).
#ifdef MuseEngineDir
Source: "{#MuseEngineDir}\*"; Excludes: "{#CudaRuntimeFiles}"; DestDir: "{app}\engine-muse"; Flags: ignoreversion recursesubdirs createallsubdirs
Source: "{#CudaRuntimeDir}\*"; DestDir: "{app}\engine-muse"; Flags: ignoreversion
#endif

[UninstallDelete]
; The kept installers (KeepInstaller): copies made by Setup, so not in its uninstall log.
Type: filesandordirs; Name: "{app}\installers"
; The updater's folder (`service install` makes it: state, downloads, log) and the files it shares with the
; agent in the data folder (node/updater); the data folder's other files stay unless /PURGEDATA.
Type: filesandordirs; Name: "{app}\updates"
Type: files; Name: "{commonappdata}\AIsAtHome\update-*.json"

[InstallDelete]
; Before the tray (v0.4.x): the Start-menu entry was an Internet shortcut.
Type: files; Name: "{autoprograms}\AIs@home node.url"

[Registry]
; The tray starts at every user's login (per user, unelevated); Task Manager's Startup tab can
; turn it off.
Root: HKLM; Subkey: "Software\Microsoft\Windows\CurrentVersion\Run"; ValueType: string; ValueName: "{#TrayRunValue}"; ValueData: """{app}\aisathome-tray.exe"""; Flags: uninsdeletevalue

[Icons]
; The node's own page (status, and setup while it has no token), opened signed in by the tray
; (which also starts it when it is not running).
Name: "{autoprograms}\AIs@home node"; Filename: "{app}\aisathome-tray.exe"; Parameters: "-open"; IconFilename: "{app}\aisathome.ico"; Comment: "The AIs@home node's page"

[Run]
; The tray for the person who ran Setup, now rather than at the next login; then the page,
; signed in (a second tray start opens the page and exits).
Filename: "{app}\aisathome-tray.exe"; Flags: nowait runasoriginaluser skipifsilent
Filename: "{app}\aisathome-tray.exe"; Parameters: "-open"; Description: "Open the node's page"; Flags: postinstall nowait runasoriginaluser skipifsilent

[Code]
var
  ServiceFailed: Boolean;

{ Runs the agent's executable with Params, hidden, and copies its output into the log. }
function RunNode(const Exe, Params: String): Integer;
var
  OutFile: String;
  Lines: TArrayOfString;
  I, Code: Integer;
begin
  OutFile := ExpandConstant('{tmp}\aisathome-node-output.txt');
  DeleteFile(OutFile);
  { cmd /S /C strips the outer quotes: "exe" params > "file" 2>&1 }
  if not Exec(ExpandConstant('{cmd}'), '/S /C ""' + Exe + '" ' + Params + ' > "' + OutFile + '" 2>&1"',
      '', SW_HIDE, ewWaitUntilTerminated, Code) then
    Code := -1;
  Result := Code;
  if LoadStringsFromFile(OutFile, Lines) then
    for I := 0 to GetArrayLength(Lines) - 1 do
      Log('aisathome-node ' + Params + ': ' + Lines[I]);
  Log('aisathome-node ' + Params + ': exit code ' + IntToStr(Result));
end;

{ Closes every running tray (all users) before its file is replaced or removed: the trays in
  this session quit when asked, the others are ended. Not fatal: a tray left running only means
  Setup asks to close it or to restart. }
procedure QuitTrays(const Exe: String);
var
  Code: Integer;
begin
  if not FileExists(Exe) then
    Exit;
  if not Exec(Exe, '-quit', '', SW_HIDE, ewWaitUntilTerminated, Code) then
    Code := -1;
  Log('aisathome-tray -quit: exit code ' + IntToStr(Code));
end;

{ An update: close the trays and stop the running service with the new programs before their
  files are replaced. }
function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  Code: Integer;
begin
  Result := '';
  ExtractTemporaryFile('aisathome-tray.exe');
  QuitTrays(ExpandConstant('{tmp}\aisathome-tray.exe'));
  ExtractTemporaryFile('aisathome-node.exe');
  Code := RunNode(ExpandConstant('{tmp}\aisathome-node.exe'), 'service stop');
  if Code <> 0 then
    Result := 'The running AIs@home node service could not be stopped (exit code ' + IntToStr(Code) +
      '). Stop it in the Services window, then run Setup again.';
end;

(* One of the installers folder's name files (current.txt, previous.txt): '' when missing. *)
function ReadName(const FileName: String): String;
var
  S: AnsiString;
begin
  Result := '';
  if LoadStringFromFile(FileName, S) then
    Result := Trim(String(S));
end;

(* Runs a program hidden and logs its exit code; True when it ran and exited with 0. *)
function RunLogged(const Exe, Params: String): Boolean;
var
  Code: Integer;
begin
  if not Exec(Exe, Params, '', SW_HIDE, ewWaitUntilTerminated, Code) then
    Code := -1;
  Log(Exe + ' ' + Params + ': exit code ' + IntToStr(Code));
  Result := Code = 0;
end;

(* Gives Dir and everything in it to administrators and SYSTEM alone (users may read): a rollback runs its
   installers as administrator, and the program folder may be one other accounts can write to. *)
function SecureDir(const Dir: String): Boolean;
var
  Icacls: String;
begin
  Icacls := ExpandConstant('{sys}\icacls.exe');
  (* The folder's own list (inheritance flags apply to folders only: on a file they leave it with an empty
     list), then its files inherit it (/reset; exits non-zero while the folder is empty), then the owner. *)
  Result := RunLogged(Icacls, '"' + Dir + '" /inheritance:r /grant:r *S-1-5-32-544:(OI)(CI)F ' +
      '*S-1-5-18:(OI)(CI)F *S-1-5-32-545:(OI)(CI)RX /Q');
  RunLogged(Icacls, '"' + Dir + '\*" /reset /T /C /Q');
  Result := Result and RunLogged(Icacls, '"' + Dir + '" /setowner *S-1-5-32-544 /T /C /Q');
end;

(* The agent answers on its page's port: `status -json` exits 0 (connected) or 1 (not connected), 3 while
   nothing answers. Waits up to Seconds. *)
function AgentAnswers(Seconds: Integer): Boolean;
var
  I, Code: Integer;
begin
  Result := False;
  for I := 1 to Seconds do
  begin
    Code := RunNode(ExpandConstant('{app}\aisathome-node.exe'), 'status -json');
    if (Code = 0) or (Code = 1) then
    begin
      Result := True;
      Exit;
    end;
    Sleep(1000);
  end;
end;

(* Keeps this installer for a rollback (node/rollback): a copy in the installers folder, named in
   current.txt. previous.txt names the last installer before it whose install set the service up and saw
   the agent answer (Passed, kept as <name>.ok): the installer that ran before becomes previous only if it
   had. Only those two are kept. Run from that folder (a rollback), Setup copies nothing, and the installer
   rolled away from becomes previous. When a copy or a write fails, nothing is deleted. *)
procedure KeepInstaller(Passed: Boolean);
var
  Dir, Me, Src, Cur, Prev, Name: String;
  Rec: TFindRec;
  Copied, Written: Boolean;
begin
  Dir := ExpandConstant('{app}\installers');
  Me := 'AIsAtHome-node-setup-{#AppVersion}.exe';
  Src := ExpandConstant('{srcexe}');
  if not ForceDirectories(Dir) or not SecureDir(Dir) then
  begin
    Log('KeepInstaller: cannot make ' + Dir + ' for administrators only: no rollback to this release');
    Exit;
  end;
  Cur := ReadName(Dir + '\current.txt');
  Prev := ReadName(Dir + '\previous.txt');
  Copied := True;
  if CompareText(RemoveBackslashUnlessRoot(ExtractFileDir(Src)), Dir) <> 0 then
  begin
    Copied := FileCopy(Src, Dir + '\' + Me, False);
    if not Copied then
      Log('KeepInstaller: cannot copy ' + Src + ' to ' + Dir + ': no rollback to this release');
  end;
  if (Cur <> '') and (CompareText(Cur, Me) <> 0) and FileExists(Dir + '\' + Cur + '.ok') and
      FileExists(Dir + '\' + Cur) then
    Prev := Cur;
  if CompareText(Prev, Me) = 0 then
    Prev := '';
  DeleteFile(Dir + '\' + Me + '.ok');
  Written := True;
  if Passed and Copied then
    Written := SaveStringToFile(Dir + '\' + Me + '.ok', '', False);
  Written := Written and SaveStringToFile(Dir + '\current.txt', Me, False);
  if Prev <> '' then
    Written := Written and SaveStringToFile(Dir + '\previous.txt', Prev, False)
  else if FileExists(Dir + '\previous.txt') then
    Written := Written and DeleteFile(Dir + '\previous.txt');
  if Written and Copied and FindFirst(Dir + '\*', Rec) then
  try
    repeat
      Name := Rec.Name;
      if ((Rec.Attributes and FILE_ATTRIBUTE_DIRECTORY) = 0) and (CompareText(Name, Me) <> 0) and
          (CompareText(Name, Me + '.ok') <> 0) and (CompareText(Name, 'current.txt') <> 0) and
          (CompareText(Name, 'previous.txt') <> 0) and (CompareText(Name, 'rollback-setup.log') <> 0) and
          ((Prev = '') or ((CompareText(Name, Prev) <> 0) and (CompareText(Name, Prev + '.ok') <> 0))) then
        DeleteFile(Dir + '\' + Name);
    until not FindNext(Rec);
  finally
    FindClose(Rec);
  end;
  (* The files written above, for administrators only as well. *)
  SecureDir(Dir);
  Log('KeepInstaller: current ' + Me + ', previous ' + Prev);
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  Code: Integer;
begin
  if CurStep = ssPostInstall then
  begin
    Code := RunNode(ExpandConstant('{app}\aisathome-node.exe'), 'service install -start');
    if Code <> 0 then
    begin
      ServiceFailed := True;
      SuppressibleMsgBox('The AIs@home node service could not be set up or started (exit code ' +
        IntToStr(Code) + '). Setup''s log has the details.', mbError, MB_OK, IDOK);
    end;
    KeepInstaller((not ServiceFailed) and AgentAnswers(60));
  end;
end;

function GetCustomSetupExitCode: Integer;
begin
  Result := 0;
  if ServiceFailed then
    Result := 10;
end;

function HasParam(const Name: String): Boolean;
var
  I: Integer;
begin
  Result := False;
  for I := 1 to ParamCount do
    if CompareText(ParamStr(I), Name) = 0 then
      Result := True;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  Code: Integer;
  Data: String;
begin
  if CurUninstallStep = usUninstall then
  begin
    { Before the files go: close the trays, stop and remove the service. }
    QuitTrays(ExpandConstant('{app}\aisathome-tray.exe'));
    Code := RunNode(ExpandConstant('{app}\aisathome-node.exe'), 'service uninstall');
    if Code <> 0 then
      SuppressibleMsgBox('The AIs@home node service could not be removed (exit code ' + IntToStr(Code) +
        '). Setup''s log has the details.', mbError, MB_OK, IDOK);
  end
  else if CurUninstallStep = usPostUninstall then
  begin
    Data := ExpandConstant('{commonappdata}\AIsAtHome');
    if DirExists(Data) then
    begin
      if UninstallSilent then
      begin
        if HasParam('/PURGEDATA') then
          DelTree(Data, True, True, True);
      end
      else if MsgBox('Also delete the node''s data in ' + Data + '?' + #13#10#13#10 +
          'It holds the downloaded model (about 14 GB) and the node''s token, settings and history. ' +
          'Choose No to keep them for a later install.', mbConfirmation, MB_YESNO or MB_DEFBUTTON2) = IDYES then
        DelTree(Data, True, True, True);
    end;
  end;
end;
