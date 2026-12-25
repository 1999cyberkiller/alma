# End-to-end check (fa6) of the Windows packaging residuals of the Electron
# takeover, against a per-machine Electron install:
#
#   1. packages the native app 0.5.0 (almapack, minirepo fixture) signed by
#      ALMA_WIN_SIGN_COMMAND with a throwaway self-signed certificate (in
#      LocalMachine\My only: an ssh session has no DPAPI key for
#      CurrentUser; never trusted, removed with its key afterwards), and the old
#      Electron app 0.4.472 (z1-electron-fixture);
#   2. installs the old app for all users (/S /allusers: C:\Program
#      Files\Alma, HKLM keys, all-users shortcuts) and pins it to the
#      sandboxed taskbar folder;
#   3. the old app updates itself: NsisUpdater runs the native installer,
#      which starts itself elevated with --fa6-machine-cleanup (no prompt:
#      win-run's session is already elevated), runs Electron's uninstaller
#      for all users and installs per-user;
#   4. checks: no HKLM keys, Program Files\Alma or all-users shortcuts are
#      left; the HKCU entry is the native app; the pin and a desktop
#      shortcut point at the native Alma.exe; the shortcuts carry the
#      AppUserModelID me.cyberkiller1999.astra.desk and so does the process (--self-test
#      --aumid); Alma.exe, alma-server.exe, the uninstaller and the
#      installer are signed by the throwaway certificate;
#   5. uninstalls the native app: the Run value (the carried-over login
#      item) and its StartupApproved state are gone.
#
#   win-run -C <desktop-native> 'powershell -NoProfile -ExecutionPolicy Bypass
#     -File scripts\fa6-machine-takeover-win.ps1'
#
# The old app is installed under its own identity (appId
# me.cyberkiller1999.astra.desk.fa6e2e, productName AlmaFa6, scheme almafa6e2e;
# almapack takes it from ALMA_E2E_FA6_MACHINE_ID), so a real per-machine
# Alma (Program Files\Alma, its HKLM keys, all-users shortcuts and alma://
# class) is never touched.
#
# Nothing is published. Per-user stores point into a temporary folder as in
# z1-electron-takeover-win.ps1; the per-machine install, its keys and
# shortcuts are checked absent first and removed afterwards.
param([int]$Port = 0, [int]$ServerPort = 0)
function FreePort { $l = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0); $l.Start(); $n = $l.LocalEndpoint.Port; $l.Stop(); $n }
if (-not $Port) { $Port = FreePort }
if (-not $ServerPort) { $ServerPort = FreePort }
$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')
$wt = (Get-Location).Path
$fixture = Join-Path $PSScriptRoot 'z1-electron-fixture'
$old = '0.4.472'
$new = '0.5.0'
$guid = '53efb302-dbc3-52a1-8bb5-041beae96976'
$uninstKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\$guid"
$swKey = "HKCU:\Software\$guid"
# electron-builder's uninstall GUID: UUID v5 of the appId in its namespace.
function BuilderGUID($appId) {
    $ns = [byte[]]('50e065bc313411e69bab38c9862bdaf3' -split '(..)' -ne '' | ForEach-Object { [Convert]::ToByte($_, 16) })
    $h = [Security.Cryptography.SHA1]::Create().ComputeHash($ns + [Text.Encoding]::UTF8.GetBytes($appId))
    $h[6] = ($h[6] -band 0x0f) -bor 0x50
    $h[8] = ($h[8] -band 0x3f) -bor 0x80
    $x = -join ($h[0..15] | ForEach-Object { $_.ToString('x2') })
    '{0}-{1}-{2}-{3}-{4}' -f $x.Substring(0, 8), $x.Substring(8, 4), $x.Substring(12, 4), $x.Substring(16, 4), $x.Substring(20)
}
if ((BuilderGUID 'me.cyberkiller1999.astra.desk') -ne $guid) { throw "FAIL: BuilderGUID me.cyberkiller1999.astra.desk = $(BuilderGUID 'me.cyberkiller1999.astra.desk')" }
$mAppId = 'me.cyberkiller1999.astra.desk.fa6e2e'
$mProduct = 'AlmaFa6'
$mScheme = 'almafa6e2e'
$mguid = BuilderGUID $mAppId
$machineKeys = @(
    "HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\$mguid",
    "HKLM:\Software\$mguid",
    "HKLM:\Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\$mguid",
    "HKLM:\Software\WOW6432Node\$mguid",
    "HKLM:\Software\Classes\$mScheme")
$machineDir = Join-Path $env:ProgramFiles $mProduct
$machineLinks = @(
    (Join-Path ([Environment]::GetFolderPath('CommonDesktopDirectory')) "$mProduct.lnk"),
    (Join-Path ([Environment]::GetFolderPath('CommonPrograms')) "$mProduct.lnk"))
$runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$approvedKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run'
function AlmaPaths {
    @{
        inst  = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Programs\Alma'
        links = @(
            (Join-Path ([Environment]::GetFolderPath('Desktop')) 'Alma.lnk'),
            (Join-Path ([Environment]::GetFolderPath('Programs')) 'Alma.lnk'),
            (Join-Path ([Environment]::GetFolderPath('ApplicationData')) 'Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar\Astra.lnk'))
    }
}
$real = AlmaPaths
$realProfile = $env:USERPROFILE
$inst = $real.inst
$links = $real.links

function Fail($msg) { throw "FAIL: $msg" }
function Step($msg) { Write-Host "== $msg" }
function Ok($msg) { Write-Host "ok: $msg" }
function LinkID($path) {
    $sh = New-Object -ComObject Shell.Application
    $item = $sh.NameSpace((Split-Path $path)).ParseName((Split-Path -Leaf $path))
    if ($item) { "$($item.ExtendedProperty('System.AppUserModel.ID'))" } else { '' }
}

# Preflight: no Alma of this user or of the machine is touched.
foreach ($k in @($uninstKey, $swKey) + $machineKeys) { if (Test-Path $k) { Fail "$k exists: not touching it" } }
if (Test-Path $inst) { Fail "$inst exists: not touching it" }
if (Test-Path $machineDir) { Fail "$machineDir exists: not touching it" }
$hadRun = $null -ne (Get-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue)
if ($hadRun) { Fail 'this user has a Run\me.cyberkiller1999.astra.desk value: not touching it' }
$hadLinks = @(@($links) + $machineLinks | Where-Object { Test-Path $_ })
if ($hadLinks) { Fail "Alma shortcuts exist: $hadLinks" }
$elevated = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if (-not $elevated) { Fail 'needs an elevated session (a per-machine install)' }

$t = Join-Path $env:TEMP ('alma-fa6-machine-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory $t | Out-Null
$urlBackup = Join-Path $t 'alma-url.reg'
$hadUrl = Test-Path 'HKCU:\Software\Classes\alma'
if ($hadUrl) { cmd /c "reg export HKCU\Software\Classes\alma `"$urlBackup`" /y >nul 2>&1" }
if ($hadUrl -and -not (Test-Path $urlBackup)) { Fail 'could not export HKCU\Software\Classes\alma' }
$server = $null
$cert = $null
$sb = Join-Path $t 'sandbox'
$saved = @{}
foreach ($v in 'APPDATA', 'LOCALAPPDATA', 'HOME', 'USERPROFILE', 'ALMA_PORT', 'ALMA_DATA_DIR', 'Z1_SERVER_LOG', 'Z1_USERDATA', 'Z1_LOG', 'Z1_SEED', 'Z1_LOGIN', 'Z1_INSTALL', 'Z1_FEED_URL', 'Z1_OUT', 'ALMA_WIN_SIGN_COMMAND', 'FA6_THUMB', 'ALMA_SELFTEST_REPORT', 'ALMA_E2E_FA6_MACHINE_ID', 'Z1_APP_ID', 'Z1_PRODUCT', 'Z1_SCHEME', 'ALMA_FA6_NO_CLI') {
    $saved[$v] = [Environment]::GetEnvironmentVariable($v, 'Process')
}
$pass = $false
try {
    Step 'a throwaway code signing certificate'
    $cert = New-SelfSignedCertificate -Type CodeSigningCert -Subject 'CN=Alma fa6 e2e (throwaway)' -CertStoreLocation Cert:\LocalMachine\My -NotAfter (Get-Date).AddDays(1)
    $env:FA6_THUMB = $cert.Thumbprint
    Set-Content "$t\sign.ps1" @'
param($f)
$c = Get-Item "Cert:\LocalMachine\My\$env:FA6_THUMB"
$r = Set-AuthenticodeSignature -FilePath $f -Certificate $c -HashAlgorithm SHA256
if (-not $r.SignerCertificate) { Write-Error "not signed: $f ($($r.StatusMessage))"; exit 1 }
Add-Content -Path (Join-Path $PSScriptRoot 'signed.log') -Value $f
'@
    $env:ALMA_WIN_SIGN_COMMAND = "powershell -NoProfile -ExecutionPolicy Bypass -File `"$t\sign.ps1`" %1"
    Ok "certificate $($cert.Thumbprint)"

    Step 'build almapack and the native app, signed'
    go build -o "$t\almapack.exe" ./cmd/almapack
    if ($LASTEXITCODE) { Fail 'go build' }
    Copy-Item -Recurse "$fixture\minirepo" "$t\minirepo"
    Push-Location "$t\minirepo"
    npm install --no-audit --no-fund --loglevel=error
    if ($LASTEXITCODE) { Fail 'npm install (minirepo)' }
    Pop-Location
    $env:ALMA_E2E_FA6_MACHINE_ID = "$mguid;$mProduct"
    & "$t\almapack.exe" -repo "$t\minirepo" -version $new -server-patches none -vendor none -feed-url "http://127.0.0.1:$Port/" -out "$t\native"
    if ($LASTEXITCODE) { Fail "almapack $new" }
    $env:ALMA_WIN_SIGN_COMMAND = $saved['ALMA_WIN_SIGN_COMMAND']
    $rel = "$t\native\release"
    Get-Content "$t\signed.log" | ForEach-Object { Write-Host "signed: $_" }
    if (-not (Select-String -Quiet -SimpleMatch 'alma-server.exe' "$t\signed.log")) { Fail 'alma-server.exe was not signed' }
    $setupNew = "$rel\alma-$new-win-x64.exe"
    if (-not (Test-Path $setupNew)) { Fail 'no alma-<v>-win-x64.exe' }

    Step "build the old Electron app $old"
    New-Item -ItemType Directory "$t\fx" | Out-Null
    Get-ChildItem $fixture -Exclude minirepo, node_modules, out, dist | Copy-Item -Destination "$t\fx" -Recurse
    Push-Location "$t\fx"
    npm install --no-audit --no-fund --loglevel=error
    if ($LASTEXITCODE) { Fail 'npm install (fixture)' }
    node build.mjs
    if ($LASTEXITCODE) { Fail 'esbuild' }
    $env:Z1_FEED_URL = "http://127.0.0.1:$Port/"
    $env:Z1_OUT = "$t\old"
    $env:Z1_APP_ID = $mAppId
    $env:Z1_PRODUCT = $mProduct
    $env:Z1_SCHEME = $mScheme
    npx electron-builder --win --x64 --config electron-builder.config.cjs --publish never
    if ($LASTEXITCODE) { Fail 'electron-builder' }
    Pop-Location
    $setupOld = "$t\old\alma-$old-win-x64.exe"
    if (-not (Test-Path $setupOld)) { Fail "no $setupOld" }

    Step 'sandbox the per-user stores'
    foreach ($d in 'Roaming', 'Local', 'home', 'data') { New-Item -ItemType Directory "$sb\$d" | Out-Null }
    $env:APPDATA = "$sb\Roaming"
    $env:LOCALAPPDATA = "$sb\Local"
    $env:HOME = "$sb\home"
    $env:USERPROFILE = "$sb\home"
    # The app would write the alma command and add its folder to the real
    # user's PATH (HKCU\Environment), which the sandbox does not cover.
    $env:ALMA_FA6_NO_CLI = '1'
    $env:ALMA_PORT = "$ServerPort"
    $env:ALMA_DATA_DIR = "$sb\data"
    $env:Z1_SERVER_LOG = "$t\server.log"
    $env:Z1_USERDATA = "$sb\Roaming\astra-app"
    $env:Z1_LOG = "$t\old.log"
    $swap = { param($p) if ($p.StartsWith($realProfile, 'OrdinalIgnoreCase')) { "$sb\home" + $p.Substring($realProfile.Length) } else { $p } }
    $inst = & $swap $real.inst
    $links = @($real.links | ForEach-Object { & $swap $_ })
    Ok "install folder $inst; shortcuts $($links -join ', ')"

    Step "install $old for all users, silently"
    $p = Start-Process -FilePath $setupOld -ArgumentList '/S /allusers' -Wait -PassThru
    if ($p.ExitCode) { Fail "old installer exit code $($p.ExitCode)" }
    if (-not (Test-Path "$machineDir\$mProduct.exe")) { Fail "no $machineDir\$mProduct.exe" }
    $mk = $machineKeys | Where-Object { Test-Path $_ }
    Ok "Electron in $machineDir; keys $($mk -join ', ')"
    if (Test-Path $uninstKey) { Fail 'a per-user entry too' }
    foreach ($l in $machineLinks) { if (-not (Test-Path $l)) { Fail "no $l" } }
    New-Item -ItemType Directory -Force (Split-Path $links[2]) | Out-Null
    $sh = New-Object -ComObject WScript.Shell
    $pin = $sh.CreateShortcut($links[2]); $pin.TargetPath = "$machineDir\$mProduct.exe"; $pin.Save()
    Ok "pinned: $($links[2]) -> $machineDir\$mProduct.exe"

    Step "serve $rel on 127.0.0.1:$Port"
    $js = @'
const http = require('http'), fs = require('fs'), path = require('path');
const [dir, port, log] = process.argv.slice(2);
http.createServer((req, res) => {
  const f = path.join(dir, decodeURIComponent(req.url.split('?')[0]).replace(/^\/+/, ''));
  fs.appendFileSync(log, req.method + ' ' + req.url + (req.headers.range ? ' ' + req.headers.range : '') + '\n');
  fs.stat(f, (err, st) => {
    if (err || !st.isFile()) { res.writeHead(404); return res.end(); }
    res.writeHead(200, { 'Content-Length': st.size });
    fs.createReadStream(f).pipe(res);
  });
}).listen(+port, '127.0.0.1');
'@
    Set-Content "$t\serve.js" $js
    $server = Start-Process node -ArgumentList "`"$t\serve.js`" `"$rel`" $Port `"$t\http.log`"" -PassThru -WindowStyle Hidden
    Start-Sleep 1
    $feed = ''; $why = ''
    for ($i = 0; $i -lt 40 -and $feed -notmatch 'astra-app-native'; $i++) {
        try { $feed = (New-Object Net.WebClient).DownloadString("http://127.0.0.1:$Port/latest.yml") } catch { $why = "$_"; Start-Sleep -Milliseconds 500 }
    }
    if ($feed -notmatch 'astra-app-native') { Fail "our feed is not on :$Port ($why; server exited: $($server.HasExited))" }

    Step "run ${old}: seed its state, then update"
    $env:Z1_SEED = '1'
    $env:Z1_LOGIN = '1'
    $env:Z1_INSTALL = 'now'
    $oldApp = Start-Process -FilePath "$machineDir\$mProduct.exe" -ArgumentList '--disable-gpu' -PassThru
    $deadline = (Get-Date).AddMinutes(8)
    while ($true) {
        $log = if (Test-Path $env:Z1_LOG) { Get-Content $env:Z1_LOG -Raw } else { '' }
        if ($log -match 'FAIL:') { Write-Host $log; Fail 'the old app' }
        $ver = (Get-ItemProperty $uninstKey -ErrorAction SilentlyContinue).DisplayVersion
        if ($log -match 'quitAndInstall' -and $ver -eq $new -and (Test-Path $env:Z1_SERVER_LOG)) { break }
        if ((Get-Date) -gt $deadline) { Write-Host $log; Fail "not taken over: per-user entry '$ver', machine keys $(@($machineKeys | Where-Object { Test-Path $_ }) -join ', ')" }
        Start-Sleep -Milliseconds 500
    }
    Get-Content $env:Z1_LOG | Write-Host

    Step 'check the per-machine takeover'
    $left = @($machineKeys | Where-Object { Test-Path $_ })
    if ($left) { Fail "machine keys left: $left" }
    if (Test-Path $machineDir) { Fail "$machineDir left: $(@(Get-ChildItem $machineDir | Select-Object -ExpandProperty Name) -join ', ')" }
    foreach ($l in $machineLinks) { if (Test-Path $l) { Fail "$l left" } }
    Ok "$machineDir, the HKLM keys and the all-users shortcuts are gone"
    $u = Get-ItemProperty $uninstKey
    if ($u.UninstallString -notlike "*$inst\Uninstall.exe*") { Fail "UninstallString $($u.UninstallString)" }
    Ok "per-user entry: $($u.DisplayName) $($u.DisplayVersion), $($u.UninstallString)"
    foreach ($l in $links) {
        if (-not (Test-Path $l)) { Fail "no $l" }
        $target = $sh.CreateShortcut($l).TargetPath
        if ($target -ne "$inst\Astra.exe") { Fail "$l -> $target" }
    }
    Ok 'Start menu, desktop and the taskbar pin point at the native Alma.exe'

    $deadline = (Get-Date).AddSeconds(60)
    while ($true) {
        $running = @(Get-Process -Name Alma -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq "$inst\Astra.exe" })
        $ids = @($links | ForEach-Object { LinkID $_ })
        if ($running -and -not ($ids | Where-Object { $_ -ne 'me.cyberkiller1999.astra.desk' })) { break }
        if ((Get-Date) -gt $deadline) { Fail "running $($running.Count); shortcut IDs: $($ids -join ', ')" }
        Start-Sleep -Milliseconds 500
    }
    Ok "native app running; shortcut AppUserModelIDs: $($ids -join ', ')"
    $env:ALMA_SELFTEST_REPORT = "$t\aumid.json"
    Start-Process -FilePath "$inst\Astra.exe" -ArgumentList '--self-test --aumid' -Wait
    $aumid = (Get-Content "$t\aumid.json" -Raw | ConvertFrom-Json).aumid
    if ($aumid -ne 'me.cyberkiller1999.astra.desk') { Fail "process AppUserModelID '$aumid'" }
    Ok "process AppUserModelID $aumid"

    foreach ($f in "$inst\Astra.exe", "$inst\Uninstall.exe", $setupNew, (Get-ChildItem -Recurse $inst -Filter 'alma-server.exe' | Select-Object -First 1).FullName) {
        $s = Get-AuthenticodeSignature $f
        if (-not $s.SignerCertificate -or $s.SignerCertificate.Thumbprint -ne $cert.Thumbprint) { Fail "$f not signed by the throwaway certificate ($($s.Status))" }
        Ok "signed: $f"
    }

    Step 'uninstall the native app'
    $deadline = (Get-Date).AddSeconds(20)
    while (-not (Get-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue)) {
        if ((Get-Date) -gt $deadline) { Fail 'the login item was not carried over (no Run value to remove)' }
        Start-Sleep -Milliseconds 500
    }
    Ok "Run value: $((Get-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk').'me.cyberkiller1999.astra.desk')"
    $un = Start-Process -FilePath "$inst\Uninstall.exe" -ArgumentList "/S _?=$inst" -Wait -PassThru
    if ($un.ExitCode) { Fail "uninstaller exit $($un.ExitCode)" }
    if (Get-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue) { Fail 'the Run value is left' }
    if (Get-ItemProperty $approvedKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue) { Fail 'the StartupApproved value is left' }
    if (Test-Path $uninstKey) { Fail 'the uninstall entry is left' }
    Ok 'uninstalled: no Run or StartupApproved value, no uninstall entry'
    $pass = $true
    Write-Host "PASS: per-machine Electron $old -> per-user native $new; AUMID, signing, Run value"
} finally {
    Step 'clean up'
    if ($server) { Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue }
    $ours = { param($pr) $pr.Path -and ($pr.Path.StartsWith($inst, 'OrdinalIgnoreCase') -or $pr.Path.StartsWith($t, 'OrdinalIgnoreCase') -or $pr.Path.StartsWith($machineDir, 'OrdinalIgnoreCase')) }
    Get-Process | Where-Object { & $ours $_ } | ForEach-Object { Write-Host "kill $($_.Id) $($_.Path)"; Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
    Start-Sleep 1
    foreach ($un in "$inst\Uninstall.exe", "$inst\Uninstall Alma.exe") {
        if (Test-Path $un) { Start-Process -FilePath $un -ArgumentList "/S _?=$inst" -Wait | Out-Null; Write-Host "uninstalled with $un" }
    }
    if (Test-Path "$machineDir\Uninstall $mProduct.exe") { Start-Process -FilePath "$machineDir\Uninstall $mProduct.exe" -ArgumentList "/S /allusers _?=$machineDir" -Wait | Out-Null; Write-Host 'uninstalled the per-machine Electron app' }
    Get-Process | Where-Object { & $ours $_ } | ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
    Start-Sleep 1
    foreach ($k in @($uninstKey, $swKey) + $machineKeys) { if (Test-Path $k) { Remove-Item $k -Recurse -Force; Write-Host "removed $k" } }
    Remove-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue
    Remove-ItemProperty $approvedKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue
    foreach ($l in @($links) + $real.links + $machineLinks | Select-Object -Unique) { if (Test-Path $l) { Remove-Item $l -Force; Write-Host "removed $l" } }
    foreach ($d in @($inst, $real.inst, $machineDir) | Select-Object -Unique) { if (Test-Path $d) { Remove-Item -Recurse -Force $d -ErrorAction SilentlyContinue } }
    Remove-Item 'HKCU:\Software\Classes\alma' -Recurse -Force -ErrorAction SilentlyContinue
    if ($hadUrl) { cmd /c "reg import `"$urlBackup`" >nul 2>&1"; Write-Host 'restored HKCU\Software\Classes\alma' }
    try {
        Get-NetFirewallApplicationFilter -ErrorAction Stop | Where-Object { $_.Program -and ($_.Program.StartsWith($inst, 'OrdinalIgnoreCase') -or $_.Program.StartsWith($t, 'OrdinalIgnoreCase')) } |
            Get-NetFirewallRule | ForEach-Object { Write-Host "removed firewall rule $($_.DisplayName)"; Remove-NetFirewallRule -Name $_.Name }
    } catch { Write-Host "firewall rules: $_" }
    if ($cert) { Remove-Item "Cert:\LocalMachine\My\$($cert.Thumbprint)" -DeleteKey -Force -ErrorAction SilentlyContinue; Write-Host 'removed the throwaway certificate' }
    foreach ($v in $saved.Keys) { [Environment]::SetEnvironmentVariable($v, $saved[$v], 'Process') }
    # esbuild's service and Defender's scan hold files for a moment.
    for ($i = 0; $i -lt 10 -and (Test-Path $t); $i++) {
        Get-Process | Where-Object { $_.Path -and $_.Path.StartsWith($t, 'OrdinalIgnoreCase') } | ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
        Remove-Item -Recurse -Force $t -ErrorAction SilentlyContinue
        if (Test-Path $t) { Start-Sleep 2 }
    }
    $left = @()
    foreach ($d in @($inst, $real.inst, $machineDir, $t) | Select-Object -Unique) { if (Test-Path $d) { $left += $d } }
    foreach ($k in @($uninstKey, $swKey) + $machineKeys) { if (Test-Path $k) { $left += $k } }
    foreach ($l in @($links) + $real.links + $machineLinks | Select-Object -Unique) { if (Test-Path $l) { $left += $l } }
    if (Get-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue) { $left += 'Run\me.cyberkiller1999.astra.desk' }
    if ($cert -and (Test-Path "Cert:\LocalMachine\My\$($cert.Thumbprint)")) { $left += 'certificate' }
    if ($left) { Write-Host "LEFT BEHIND: $($left -join '; ')" } else { Write-Host 'clean: no install, keys, shortcuts, certificate or temp folder left' }
}
if (-not $pass) { exit 1 }
