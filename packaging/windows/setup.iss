; Compile on a Windows build machine with Inno Setup 6. scripts/build-windows-setup.ps1 stages the payload.
[Setup]
AppId=BreeblyDesktop
AppName=Breebly
AppVersion={#ReleaseVersion}
AppPublisher=Breebly
AppPublisherURL=https://github.com/bidhata/Breebly
DefaultDirName={localappdata}\Programs\Breebly
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
DisableDirPage=yes
DisableProgramGroupPage=yes
DisableWelcomePage=no
CloseApplications=yes
RestartApplications=no
OutputDir={#OutputPath}
OutputBaseFilename=Breebly-Setup-Windows-x64
SetupIconFile=breebly.ico
UninstallDisplayIcon={app}\breebly-companion.exe
Compression=lzma2
SolidCompression=yes
WizardStyle=modern

[Files]
Source: "{#Payload}\breebly-companion.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#Payload}\Chrome\*"; DestDir: "{app}\Chrome"; Flags: ignoreversion recursesubdirs createallsubdirs
Source: "{#Payload}\Firefox\*"; DestDir: "{app}\Firefox"; Flags: ignoreversion recursesubdirs createallsubdirs

[Run]
Filename: "{app}\breebly-companion.exe"; Parameters: "--install"; Flags: runhidden waituntilterminated; AfterInstall: CheckRegistration
Filename: "{code:ChromePath}"; Parameters: "chrome://extensions/"; Description: "Open Chrome's extensions page"; Flags: postinstall nowait skipifsilent; Check: HasChrome

[UninstallRun]
Filename: "{app}\breebly-companion.exe"; Parameters: "--uninstall"; Flags: runhidden waituntilterminated; RunOnceId: "UnregisterBreebly"

[Messages]
WelcomeLabel2=This installs Breebly for your Windows account. No administrator password or ZIP extraction is needed.%n%nFinish any downloads before updating. After setup, you will enable the extension in your browser.
FinishedHeadingLabel=Breebly is installed
FinishedLabel=1. Copy the folder below, then click Finish to open Chrome.%n2. Turn on Developer mode. Click Load unpacked and paste the folder.%n3. Pin Breebly from the puzzle-piece menu.%n%nAlready using this folder? Click Reload on Breebly instead.

[Code]
function ChromePath(Param: String): String;
begin
  Result := ExpandConstant('{localappdata}\Google\Chrome\Application\chrome.exe');
  if not FileExists(Result) then Result := ExpandConstant('{commonpf64}\Google\Chrome\Application\chrome.exe');
  if not FileExists(Result) then Result := ExpandConstant('{commonpf32}\Google\Chrome\Application\chrome.exe');
end;

function HasChrome: Boolean;
begin
  Result := FileExists(ChromePath(''));
end;

procedure CheckRegistration;
var
  ExitCode: Integer;
begin
  if not Exec(ExpandConstant('{app}\breebly-companion.exe'), '--diagnostic', '', SW_HIDE, ewWaitUntilTerminated, ExitCode) or (ExitCode <> 0) then
    RaiseException('Breebly could not verify browser registration. Close your browsers and run setup again.');
end;

procedure CurPageChanged(CurPageID: Integer);
var
  Folder: TNewEdit;
  Top: Integer;
begin
  if CurPageID <> wpFinished then Exit;
  Top := WizardForm.FinishedLabel.Top + WizardForm.FinishedLabel.Height + ScaleY(6);
  Folder := TNewEdit.Create(WizardForm);
  Folder.Parent := WizardForm.FinishedPage;
  Folder.SetBounds(WizardForm.FinishedLabel.Left, Top, WizardForm.FinishedLabel.Width, ScaleY(22));
  Folder.ReadOnly := True;
  Folder.Text := ExpandConstant('{app}\Chrome');
  Folder.TabStop := True;
  WizardForm.RunList.Top := Folder.Top + Folder.Height + ScaleY(6);
  if Folder.CanFocus then WizardForm.ActiveControl := Folder;
  Folder.SelectAll;
end;
