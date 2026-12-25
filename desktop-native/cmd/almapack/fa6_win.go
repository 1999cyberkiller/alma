package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The Windows installer's include (windows.installerInclude), one file for
// all of almapack's NSIS additions, since mygo takes one include and each
// hook macro once:
//
//   - customInit: z1's takeover of a per-user Electron install (z1Init)
//     and, new, of a per-machine one (fa6MachineInit): electron-builder's
//     install-mode page lets a user install Alma for all users, into
//     C:\Program Files\Alma with HKLM keys. The native app stays a per-user
//     install (its own updates must not need UAC), so the installer asks
//     for elevation once, runs Electron's own uninstaller (/S /allusers,
//     which removes Program Files\Alma, the HKLM keys and the all-users
//     shortcuts; app data is per-user and stays) and installs per-user. A
//     declined UAC prompt leaves the Electron app as it was and stops the
//     install, as Electron's own per-machine update does.
//   - customInstall: z1Install (Electron's files in a per-user folder) and,
//     after a per-machine takeover, the user's taskbar pin and an
//     all-users desktop shortcut pointed at the new Alma.exe. The app stamps
//     the shortcuts with its AppUserModelID when it starts
//     (internal/app/fa6_aumid_windows.go).
//   - customUnInstall: the app's open-at-login Run value (and Task
//     Manager's StartupApproved state of it), which mygo's uninstaller
//     leaves, as electron-builder's does not.

// fa6Include writes the include into p.proj and sets it, with the
// takeover's uninstall key, on win.
func (p *packer) fa6Include(win map[string]any, identifier string) error {
	if err := os.MkdirAll(p.proj, 0o755); err != nil {
		return err
	}
	nsh := filepath.Join(p.proj, "almapack-installer.nsh")
	if err := os.WriteFile(nsh, []byte(fa6NSIS(p.z1.takeover, identifier)), 0o644); err != nil {
		return err
	}
	if p.z1.takeover {
		win["uninstallKey"] = z1ElectronGUID
	}
	win["installerInclude"] = nsh
	return nil
}

// fa6NSIS is the include: z1's macros when takeover is on, the Explorer
// "Open with Astra" context menu registration, and the hooks.
func fa6NSIS(takeover bool, identifier string) string {
	var b strings.Builder
	b.WriteString("; Written by almapack (cmd/almapack/fa6_win.go).\n")
	b.WriteString("!include \"LogicLib.nsh\"\n!include \"x64.nsh\"\n!include \"FileFunc.nsh\"\n")
	if takeover {
		b.WriteString(z1NSIS)
		guid, product := fa6MachineID()
		b.WriteString(fa6MachineNSISFor(guid, product))
		b.WriteString("\n!macro customInit\n  !insertmacro fa6MachineInit\n  !insertmacro z1Init\n!macroend\n")
	}
	b.WriteString(fa6OpenWithNSIS)
	b.WriteString("\n!macro customInstall\n")
	if takeover {
		b.WriteString("  !insertmacro fa6MachineInstall\n")
	}
	b.WriteString("  !insertmacro fa6OpenWithInstall\n")
	if takeover {
		b.WriteString("  !insertmacro z1Install\n")
	}
	b.WriteString("!macroend\n")
	fmt.Fprintf(&b, `
!macro customUnInstall
  ; The Alma Screen service (Settings > Remote Access > Unlock from phone):
  ; it runs from Program Files, so removing it asks for an administrator.
  ReadRegStr $R0 HKLM "SYSTEM\CurrentControlSet\Services\AstraScreen" "ImagePath"
  ${If} $R0 != ""
  ${AndIf} ${FileExists} "$INSTDIR\alma-screen.exe"
    ExecShellWait "runas" "$INSTDIR\alma-screen.exe" "uninstall" SW_HIDE
  ${EndIf}
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" %[1]s
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run" %[1]s
  !insertmacro fa6OpenWithUnInstall
!macroend
`, fa6NSISString(identifier))
	return b.String()
}

// fa6OpenWithNSIS registers per-user Explorer "Open with Astra" context menu
// entries (folders, folder background, files, and Open With Applications) on
// install and removes them cleanly on uninstall.
const fa6OpenWithNSIS = `
!macro fa6OpenWithInstall
  WriteRegStr HKCU "Software\Classes\Directory\shell\OpenWithAstra" "" "Open with Astra"
  WriteRegStr HKCU "Software\Classes\Directory\shell\OpenWithAstra" "Icon" '"$INSTDIR\Astra.exe",0'
  WriteRegStr HKCU "Software\Classes\Directory\shell\OpenWithAstra\command" "" '"$INSTDIR\Astra.exe" "%1"'
  WriteRegStr HKCU "Software\Classes\Directory\Background\shell\OpenWithAstra" "" "Open with Astra"
  WriteRegStr HKCU "Software\Classes\Directory\Background\shell\OpenWithAstra" "Icon" '"$INSTDIR\Astra.exe",0'
  WriteRegStr HKCU "Software\Classes\Directory\Background\shell\OpenWithAstra\command" "" '"$INSTDIR\Astra.exe" "%V"'
  WriteRegStr HKCU "Software\Classes\*\shell\OpenWithAstra" "" "Open with Astra"
  WriteRegStr HKCU "Software\Classes\*\shell\OpenWithAstra" "Icon" '"$INSTDIR\Astra.exe",0'
  WriteRegStr HKCU "Software\Classes\*\shell\OpenWithAstra\command" "" '"$INSTDIR\Astra.exe" "%1"'
  WriteRegStr HKCU "Software\Classes\Applications\Astra.exe\shell\open\command" "" '"$INSTDIR\Astra.exe" "%1"'
  System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, p 0, p 0)'
!macroend

!macro fa6OpenWithUnInstall
  DeleteRegKey HKCU "Software\Classes\Directory\shell\OpenWithAstra"
  DeleteRegKey HKCU "Software\Classes\Directory\Background\shell\OpenWithAstra"
  DeleteRegKey HKCU "Software\Classes\*\shell\OpenWithAstra"
  DeleteRegKey HKCU "Software\Classes\Applications\Astra.exe"
  System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, p 0, p 0)'
!macroend
`

// fa6NSISString quotes s for NSIS.
func fa6NSISString(s string) string {
	r := strings.NewReplacer(`$`, `$$`, `"`, `$\"`, "\n", `$\n`, "\r", `$\r`)
	return `"` + r.Replace(s) + `"`
}

// fa6MachineID is the per-machine Electron install fa6MachineNSIS takes
// over: Alma's, or, for scripts/fa6-machine-takeover-win.ps1 on a machine
// with a real per-machine Alma, the fixture's ALMA_E2E_FA6_MACHINE_ID
// ("<guid>;<productName>"), so the e2e never touches the real one.
func fa6MachineID() (guid, product string) {
	guid, product = z1ElectronGUID, "Alma"
	if v := os.Getenv("ALMA_E2E_FA6_MACHINE_ID"); v != "" {
		g, n, ok := strings.Cut(v, ";")
		if ok && fa6GUIDRe.MatchString(g) && fa6ProductRe.MatchString(n) {
			logf("e2e: per-machine takeover of %s (%s)", n, g)
			return g, n
		}
		logf("ALMA_E2E_FA6_MACHINE_ID %q ignored", v)
	}
	return guid, product
}

var (
	fa6GUIDRe    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	fa6ProductRe = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)
)

// fa6MachineNSISFor is fa6MachineNSIS for the Electron install guid, product.
func fa6MachineNSISFor(guid, product string) string {
	return strings.NewReplacer("{{GUID}}", guid, "{{PRODUCT}}", product).Replace(fa6MachineNSIS)
}

// fa6MachineNSIS takes over a per-machine Electron install. The installer
// (32-bit NSIS) reads HKLM in the 64-bit view first, where
// electron-builder's x64 installer writes, then the 32-bit one.
//
// fa6MachineInit, in .onInit:
//   - run as `/S --fa6-machine-cleanup` (elevated): uninstall the
//     per-machine Electron app and quit;
//   - else, with no per-user Electron install and a per-machine one:
//     remember its desktop shortcut, start itself elevated for the cleanup
//     and wait; if the install is still there (UAC declined, or the
//     uninstall failed), stop.
//
// fa6MachineInstall, in the install section, after a cleanup: the user's
// taskbar pin (Electron's uninstaller leaves it, pointing at the removed
// exe) and the desktop shortcut go to $INSTDIR\Astra.exe.
const fa6MachineNSIS = `
Var fa6Machine
Var fa6MachineDesktop

; fa6MachineDir: Electron's per-machine install folder in $R9, or "".
!macro fa6MachineDir
  StrCpy $R9 ""
  ${If} ${RunningX64}
    SetRegView 64
    !insertmacro fa6MachineDirView
    SetRegView 32
  ${EndIf}
  ${If} $R9 == ""
    !insertmacro fa6MachineDirView
  ${EndIf}
  SetRegView default
!macroend

!macro fa6MachineDirView
  ReadRegStr $R8 HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\{{GUID}}" "UninstallString"
  ${If} $R8 != ""
    ReadRegStr $R9 HKLM "Software\{{GUID}}" "InstallLocation"
    ${If} $R9 == ""
      StrCpy $R9 "$PROGRAMFILES64\{{PRODUCT}}"
    ${EndIf}
  ${EndIf}
!macroend

!macro fa6MachineInit
  Push $R7
  Push $R8
  Push $R9
  StrCpy $fa6Machine ""
  ${GetParameters} $R7
  ClearErrors
  ${GetOptions} $R7 "--fa6-machine-cleanup" $R8
  ${IfNot} ${Errors}
    !insertmacro fa6MachineDir
    ${If} $R9 != ""
      ${If} ${FileExists} "$R9\Uninstall {{PRODUCT}}.exe"
        ExecWait '"$R9\Uninstall {{PRODUCT}}.exe" /S /allusers _?=$R9'
        Delete "$R9\Uninstall {{PRODUCT}}.exe"
        RMDir "$R9"
      ${EndIf}
      ; The keys go even when the uninstaller is missing or failed, so the
      ; install goes on; files it could not remove stay in Program Files.
      ${If} ${RunningX64}
        SetRegView 64
        DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\{{GUID}}"
        DeleteRegKey HKLM "Software\{{GUID}}"
      ${EndIf}
      SetRegView 32
      DeleteRegKey HKLM "Software\Microsoft\Windows\CurrentVersion\Uninstall\{{GUID}}"
      DeleteRegKey HKLM "Software\{{GUID}}"
      SetRegView default
    ${EndIf}
    SetErrorLevel 0
    Quit
  ${EndIf}
  ReadRegStr $R8 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\` + z1ElectronGUID + `" "UninstallString"
  ${If} $R8 == ""
    !insertmacro fa6MachineDir
    ${If} $R9 != ""
      SetShellVarContext all
      ${If} ${FileExists} "$DESKTOP\{{PRODUCT}}.lnk"
        StrCpy $fa6MachineDesktop "1"
      ${EndIf}
      SetShellVarContext current
      ClearErrors
      ExecShellWait "runas" "$EXEPATH" "/S --fa6-machine-cleanup"
      !insertmacro fa6MachineDir
      ${If} $R9 != ""
        MessageBox MB_ICONSTOP|MB_OK "Alma is installed for all users in $R9. Installing this version for you needs administrator rights once, to remove that install." /SD IDOK
        SetErrorLevel 2
        Quit
      ${EndIf}
      StrCpy $fa6Machine "1"
    ${EndIf}
  ${EndIf}
  Pop $R9
  Pop $R8
  Pop $R7
!macroend

!macro fa6MachineInstall
  ${If} $fa6Machine == "1"
    SetOutPath "$INSTDIR"
    ${If} ${FileExists} "$APPDATA\Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar\Astra.lnk"
      CreateShortCut "$APPDATA\Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar\Astra.lnk" "$INSTDIR\Astra.exe"
    ${EndIf}
    ${If} $fa6MachineDesktop == "1"
      CreateShortCut "$DESKTOP\Astra.lnk" "$INSTDIR\Astra.exe"
    ${EndIf}
  ${EndIf}
!macroend
`

// fa6SignServer signs the bundled Node, runtime\alma-server.exe, with the
// command that signs Alma.exe (ALMA_WIN_SIGN_COMMAND, or almapack's own
// -x4-win-sign with WIN_CSC_LINK): z1PatchExe removes Node's signature, and
// mygo signs only the app's executable, its installer and uninstaller.
func (p *packer) fa6SignServer(file string) error {
	if p.goos != "windows" || p.x4.signDryRun {
		return nil
	}
	if sc := os.Getenv("ALMA_WIN_SIGN_COMMAND"); sc != "" {
		logf("Signing %s with ALMA_WIN_SIGN_COMMAND", filepath.Base(file))
		if err := fa6Shell(strings.ReplaceAll(sc, "%1", x4Quote(file))); err != nil {
			return fmt.Errorf("ALMA_WIN_SIGN_COMMAND %s: %w", filepath.Base(file), err)
		}
		return nil
	}
	if p.x4.winSignCommand == "" {
		return nil
	}
	logf("Signing %s (sha1 + sha256)", filepath.Base(file))
	return x4WinSign(file)
}

// fa6SignPlan is the file fa6SignServer signs, for the dry-run plan.
func (p *packer) fa6SignPlan() string {
	target := p.goos + "-" + p.goarch
	return filepath.Join(p.wt, "build", ".pack", target, "resources", target, filepath.FromSlash(z1RuntimeRel("windows")))
}
