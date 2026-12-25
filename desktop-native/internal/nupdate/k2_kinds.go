package nupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Install kinds other than the zip swap of update.go, as electron-updater
// has them:
//
//   - K2KindNSIS (NsisUpdater): an app that mygo's NSIS installer put in
//     place (Uninstall.exe next to the executable) updates by running the
//     next version's installer silently (/S) into its own folder, once the
//     app has quit, so the installer keeps its registry entry, shortcuts
//     and uninstaller current. The feed lists the installer as
//     astra-app-<v>-win-<arch>.exe (z1_latest.go); a feed without one falls back to the
//     zip swap, which works for a per-user folder too.
//   - K2KindAppImage (AppImageUpdater): an app running from an AppImage
//     ($APPIMAGE) downloads astra-app-<v>-linux-x86_64.AppImage next to
//     it and, once the app has quit, moves it over the old file (or, when
//     the old file's name carries its version, to the new version's name
//     and removes the old one).
//
// Both download through Updater.download: sha512 and size against the
// feed, and a differential download against a base (k2BasePath) when the
// feed has a <file>.blockmap.
const (
	K2KindNSIS     = "nsis"
	K2KindAppImage = "appimage"
)

// k2DetectKind sets c.K2Kind (and, for an AppImage, c.Target) from how the
// running app was installed. ALMA_UPDATE_KIND=zip turns detection off.
func k2DetectKind(c *Config) {
	if strings.TrimSpace(os.Getenv("ALMA_UPDATE_KIND")) == "zip" {
		return
	}
	switch c.GOOS {
	case "linux":
		img := strings.TrimSpace(os.Getenv("APPIMAGE"))
		if img == "" {
			x4DetectPackage(c) // x4_pkg.go: a .deb or .rpm install
			return
		}
		if abs, err := filepath.Abs(img); err == nil {
			img = abs
		}
		if st, err := os.Stat(img); err == nil && st.Mode().IsRegular() {
			c.K2Kind, c.Target = K2KindAppImage, img
		}
	case "windows":
		if st, err := os.Stat(filepath.Join(c.Target, "Uninstall.exe")); err == nil && st.Mode().IsRegular() {
			c.K2Kind = K2KindNSIS
		}
	}
}

// k2ArtifactExt is the extension of the artifact this install updates from.
func k2ArtifactExt(c *Config) string {
	switch c.K2Kind {
	case K2KindNSIS:
		return "exe"
	case K2KindAppImage:
		return "AppImage"
	case X4KindDeb, X4KindRPM:
		return c.K2Kind
	}
	return "zip"
}

// k2PickFile is PickFile for c's install kind: the installer of an NSIS
// install (else the zip), the AppImage of an AppImage (nothing else will
// do: a zip cannot replace it).
func k2PickFile(f *Feed, c *Config) (File, string, bool) {
	if c.K2Kind != "" {
		suffix := z1ArtifactSuffix(c.GOOS, c.GOARCH, k2ArtifactExt(c))
		for _, file := range f.Files {
			name := strings.ToLower(file.URL)
			if i := strings.LastIndexByte(name, '/'); i >= 0 {
				name = name[i+1:]
			}
			if file.SHA512 != "" && strings.HasSuffix(name, suffix) {
				return file, c.K2Kind, true
			}
		}
		if c.K2Kind == K2KindAppImage || x4IsPackage(c.K2Kind) {
			return File{}, "", false
		}
	}
	file, ok := PickFile(f, c.GOOS, c.GOARCH)
	return file, "", ok
}

// k2BasePath is the base of a differential download of an installer kind:
// the running AppImage itself (as AppImageUpdater diffs against it), or
// the installer of the installed version kept in the cache dir. "" is the
// zip base of c3BasePath.
func (u *Updater) k2BasePath() string {
	c := u.Config
	if c == nil {
		return ""
	}
	switch c.K2Kind {
	case K2KindAppImage:
		return c.Target
	case K2KindNSIS:
		if u.CacheDir != "" {
			return filepath.Join(u.CacheDir, "installer.exe")
		}
	}
	return ""
}

// k2Install downloads and checks an installer or AppImage update and
// starts the helper that applies it once this process exits.
func (up *Update) k2Install(ctx context.Context, progress func(done, total int64)) error {
	if x4IsPackage(up.k2Kind) {
		return up.x4Install(ctx, progress) // x4_pkg.go
	}
	u := up.u
	c := u.Config
	parent := u.k2WorkParent(up.k2Kind)
	cleanStale(parent, filepath.Base(c.Target), u.hd1StagedDir())
	work, err := os.MkdirTemp(parent, "."+filepath.Base(c.Target)+".update-")
	if err != nil {
		return fmt.Errorf("nupdate: %w", err)
	}
	hideDir(work)
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(work)
		}
	}()
	pid := u.Pid
	if pid == 0 {
		pid = os.Getpid()
	}
	var cmd *exec.Cmd
	switch up.k2Kind {
	case K2KindNSIS:
		// Not "installer.exe": Windows' installer detection asks for
		// elevation for a manifest-less exe named *install*/*setup*.
		inst := filepath.Join(work, "alma-next.exe")
		if err := u.download(ctx, up, inst, progress); err != nil {
			return err
		}
		if err := k2CheckInstaller(c, inst); err != nil {
			return err
		}
		u.k2KeepBase(inst)
		script := filepath.Join(work, "install.ps1")
		if err := os.WriteFile(script, []byte(k2NSISHelper), 0o644); err != nil {
			return err
		}
		cmd = exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", script,
			fmt.Sprint(pid), c.Target, inst, work, filepath.Join(c.Target, filepath.Base(c.Exe)))
	case K2KindAppImage:
		img := filepath.Join(work, "new.AppImage")
		if err := u.download(ctx, up, img, progress); err != nil {
			return err
		}
		if err := k2CheckAppImage(img); err != nil {
			return err
		}
		if err := os.Chmod(img, 0o755); err != nil {
			return err
		}
		script := filepath.Join(work, "swap.sh")
		if err := os.WriteFile(script, []byte(k2AppImageHelper), 0o755); err != nil {
			return err
		}
		cmd = exec.Command("/bin/sh", script, fmt.Sprint(pid), c.Target, img, work, K2AppImageDest(c.Target, c.Version, up.Version))
	default:
		return fmt.Errorf("nupdate: unknown install kind %q", up.k2Kind)
	}
	cmd.Dir = parent
	if err := ge1Arm(c, work); err != nil {
		return err
	}
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("nupdate: helper: %w", err)
	}
	go cmd.Wait()
	if err := u.hd1Stage(work, up.Version, cmd); err != nil {
		return err // the app is going with the update staged before
	}
	ok = true
	return nil
}

// k2WorkParent is where an update's work folder goes. An installer does
// not swap folders, so it need not sit on the install's volume: it waits
// in the updater's cache (%LOCALAPPDATA%\alma-native-updater), where a
// .Alma.update-N folder no longer shows up beside the install, in a folder
// of the user's own (Discord: 小布haly). An AppImage is renamed over the old
// file, so its work folder stays beside it.
func (u *Updater) k2WorkParent(kind string) string {
	c := u.Config
	if kind == K2KindNSIS && u.CacheDir != "" {
		if err := os.MkdirAll(u.CacheDir, 0o755); err == nil {
			return u.CacheDir
		}
	}
	return filepath.Dir(c.Target)
}

// k2KeepBase copies the verified installer into the cache dir: the base of
// the next differential download (the installer itself runs from the work
// dir, which the helper removes).
func (u *Updater) k2KeepBase(inst string) {
	base := u.k2BasePath()
	if base == "" || u.Config.K2Kind != K2KindNSIS {
		return
	}
	if err := os.MkdirAll(filepath.Dir(base), 0o755); err != nil {
		return
	}
	tmp := base + ".tmp"
	os.Remove(tmp)
	if err := os.Link(inst, tmp); err != nil {
		if err := c3CopyFile(inst, tmp); err != nil {
			os.Remove(tmp)
			log.Printf("updater: keeping the installer as the differential base: %v", err)
			return
		}
	}
	if err := os.Rename(tmp, base); err != nil {
		os.Remove(tmp)
	}
}

// K2AppImageDest is where an AppImage update goes: the old file's path,
// unless its name carries the running version, as Alma-1.2.0.AppImage
// does, which then becomes the new version's name.
func K2AppImageDest(target, current, next string) string {
	base := filepath.Base(target)
	if current != "" && strings.Contains(base, current) {
		return filepath.Join(filepath.Dir(target), strings.Replace(base, current, next, 1))
	}
	return target
}

// k2CheckAppImage checks a downloaded AppImage is a type 2 AppImage: an
// ELF executable with the AppImage magic "AI\x02" at offset 8.
func k2CheckAppImage(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 11)
	if _, err := io.ReadFull(f, head); err != nil {
		return fmt.Errorf("nupdate: the update is not an AppImage: %w", err)
	}
	if !bytes.Equal(head[:4], []byte("\x7fELF")) || !bytes.Equal(head[8:11], []byte("AI\x02")) {
		return errors.New("nupdate: the update is not a type 2 AppImage")
	}
	return nil
}

// k2CheckInstaller checks a downloaded installer is a Windows executable
// and, when the running app is Authenticode signed, that the installer is
// validly signed by the same subject, as NsisUpdater checks publisherName.
func k2CheckInstaller(c *Config, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	head := make([]byte, 2)
	_, err = io.ReadFull(f, head)
	f.Close()
	if err != nil || string(head) != "MZ" {
		return errors.New("nupdate: the update is not a Windows executable")
	}
	if c.GOOS != "windows" {
		return nil
	}
	cur, curOK := k2Signer(c.Exe)
	if !curOK {
		return nil // an unsigned (development) build takes any installer
	}
	next, nextOK := k2Signer(path)
	if !nextOK {
		return errors.New("nupdate: the installer's signature is not valid")
	}
	if cur != next {
		return fmt.Errorf("nupdate: the installer is signed by %q, this app by %q", next, cur)
	}
	return nil
}

// k2Signer is the subject of a file's valid Authenticode signature.
var k2Signer = func(path string) (string, bool) {
	ps := `$s = Get-AuthenticodeSignature -LiteralPath $env:K2_SIGNED_FILE; if ($s.Status -eq 'Valid') { $s.SignerCertificate.Subject } else { exit 3 }`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.Env = append(os.Environ(), "K2_SIGNED_FILE="+path)
	hideConsole(cmd) // no Terminal window flashing up while an update checks out
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(out))
	return s, s != ""
}

// The NSIS helper: wait for the app and any remaining sidecar processes
// running from its folder to exit, run the installer silently into the
// app's folder (/D= must come last and unquoted), relaunch the app when
// asked to, and leave "failed" with the exit code or start error otherwise.
const k2NSISHelper = `param([int]$procId, [string]$target, [string]$installer, [string]$work, [string]$exe)
try { Wait-Process -Id $procId -ErrorAction SilentlyContinue } catch {}
if ((Test-Path (Join-Path $work 'on-quit-only')) -and -not (Test-Path (Join-Path $work 'quit')) -and -not (Test-Path (Join-Path $work 'relaunch'))) { Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue; exit 0 }
function Remove-Retry($dir) {
  for ($i = 0; $i -lt 60 -and (Test-Path -LiteralPath $dir); $i++) {
    Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $dir) { Start-Sleep -Milliseconds 500 }
  }
}
$targetDirs = New-Object System.Collections.Generic.List[string]
function Add-TargetDir([string]$p) {
  if (-not $p) { return }
  $p = ($p -replace '^\\\\\?\\', '').Replace('/', '\').TrimEnd('\') + '\'
  foreach ($d in $targetDirs) {
    if ($d.Equals($p, [StringComparison]::OrdinalIgnoreCase)) { return }
  }
  [void]$targetDirs.Add($p)
}
Add-TargetDir $target
try { Add-TargetDir ([IO.Path]::GetFullPath($target)) } catch {}
try {
  if (Test-Path -LiteralPath $target) {
    $fso = New-Object -ComObject Scripting.FileSystemObject
    $folder = $fso.GetFolder($target)
    Add-TargetDir $folder.Path
    Add-TargetDir $folder.ShortPath
  }
} catch {}
function Test-InTargetDir([string]$path) {
  if (-not $path) { return $false }
  $norm = ($path -replace '^\\\\\?\\', '').Replace('/', '\')
  foreach ($d in $targetDirs) {
    if ($norm.StartsWith($d, [StringComparison]::OrdinalIgnoreCase)) { return $true }
  }
  return $false
}
function Get-TargetPids {
  $seen = @{}
  try {
    foreach ($c in @(Get-CimInstance Win32_Process -ErrorAction Stop)) {
      $id = [int]$c.ProcessId
      if ($id -ne $PID -and (Test-InTargetDir $c.ExecutablePath)) { $seen[$id] = $true }
    }
  } catch {}
  try {
    foreach ($p in @(Get-Process -ErrorAction Stop)) {
      $id = [int]$p.Id
      if ($id -eq $PID) { continue }
      $path = $null
      try { $path = $p.Path } catch {}
      if (-not $path) { try { $path = $p.MainModule.FileName } catch {} }
      if (Test-InTargetDir $path) { $seen[$id] = $true }
    }
  } catch {}
  return @($seen.Keys)
}
$waitDeadline = (Get-Date).AddSeconds(5)
while ((Get-Date) -lt $waitDeadline) {
  if (@(Get-TargetPids).Count -eq 0) { break }
  Start-Sleep -Milliseconds 200
}
$killRound = 0
$killDeadline = (Get-Date).AddSeconds(5)
while ((Get-Date) -lt $killDeadline) {
  $rem = @(Get-TargetPids)
  if ($rem.Count -eq 0) { break }
  foreach ($id in $rem) {
    $killed = $false
    try { Stop-Process -Id $id -Force -ErrorAction Stop; $killed = $true } catch {}
    if (-not $killed -or $killRound -gt 0) {
      try { & "$env:SystemRoot\System32\taskkill.exe" /F /PID $id 2>$null | Out-Null } catch {}
    }
  }
  $killRound++
  Start-Sleep -Milliseconds 200
}
$code = -1
$startErr = ''
try {
  $p = Start-Process -FilePath $installer -ArgumentList "/S /D=$target" -Wait -PassThru -ErrorAction Stop
  $code = $p.ExitCode
} catch { $startErr = "installer did not start: " + $_ }
if ($code -ne 0) {
  $msg = if ($startErr) { $startErr } else { "installer exit code " + $code }
  Set-Content (Join-Path $work 'failed') $msg
  if (Test-Path (Join-Path $work 'relaunch')) { Start-Process -FilePath $exe }
  Remove-Item -LiteralPath $installer -Force -ErrorAction SilentlyContinue
  exit 1
}
if (Test-Path (Join-Path $work 'relaunch')) { Start-Process -FilePath $exe }
Remove-Retry $work
`

// The AppImage helper: wait for the app to exit, move the new AppImage to
// its place, remove an old file of another name and point the launchers
// the user made for it (~/.local/share/applications, ~/Desktop) at the new
// one, relaunch outside the old AppImage's environment. A launcher is
// rewritten in place, so its mode and a desktop's "trusted" mark stay
// (Discord: yuan2514). The old image's runtime unmounts once no process
// holds its keepalive pipe; KeepInheritedFDs keeps that pipe out of this
// helper and of the Alma it relaunches (sl1_inherited_fds_linux.go).
const k2AppImageHelper = `#!/bin/sh
pid="$1"; target="$2"; new="$3"; work="$4"; dest="$5"
cd / || exit 1
while kill -0 "$pid" 2>/dev/null; do sleep 0.2; done
if [ -f "$work/on-quit-only" ] && [ ! -f "$work/quit" ] && [ ! -f "$work/relaunch" ]; then rm -rf "$work"; exit 0; fi
if ! mv -f "$new" "$dest"; then echo "move failed" >"$work/failed"; exit 1; fi
if [ "$dest" != "$target" ]; then
  rm -f "$target"
  for f in "${XDG_DATA_HOME:-$HOME/.local/share}"/applications/*.desktop "$HOME"/Desktop/*.desktop; do
    [ -f "$f" ] && grep -qF -- "$target" "$f" 2>/dev/null || continue
    tmp="$work/launcher.desktop"
    : >"$tmp" || continue
    while IFS= read -r line || [ -n "$line" ]; do
      case "$line" in
        Exec=*"$target"*|TryExec=*"$target"*) line="${line%%"$target"*}$dest${line#*"$target"}" ;;
      esac
      printf '%s\n' "$line" >>"$tmp"
    done <"$f"
    cat "$tmp" >"$f"
  done
  command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database "${XDG_DATA_HOME:-$HOME/.local/share}/applications" >/dev/null 2>&1
fi
if [ -f "$work/relaunch" ]; then
  env -u APPIMAGE -u APPDIR -u ARGV0 -u OWD /bin/sh -c 'exec "$0"' "$dest" >/dev/null 2>&1 & # a path with "=" is no assignment
fi
rm -rf "$work"
`
