# End-to-end check of the NSIS-installer update on Windows (PACKAGING.md):
# packages version A and B with their installers, installs A silently into
# a temporary folder, serves B's release folder on 127.0.0.1, has A update
# itself (the nsis kind: download, sha512, the installer check, the helper
# that runs B's installer /S into A's folder once A has quit), then checks
# the folder holds B (self-test, the uninstall entry's DisplayVersion) and
# uninstalls it.
#   win-run -C desktop-native 'powershell -NoProfile -ExecutionPolicy Bypass
#     -File scripts\k2-update-e2e-win.ps1 [-Repo <alma repo>] [-Port <n>]'
# Without -Repo it packages scripts\z1-electron-fixture\minirepo (a fake
# server, no patches, no vendored tools); without -Port it takes a free one.
# The installer writes HKCU keys (the uninstall entry and Software key under
# Electron Alma's GUID, the alma:// URL class) and Alma.lnk shortcuts; an
# Alma of this user stops the script before it touches anything, the
# uninstaller removes the rest, and an alma:// class that was there before
# is exported first and imported again after.
param([string]$Repo = '', [int]$Port = 0)
$ErrorActionPreference = 'Stop'
if ($Repo) { $Repo = (Resolve-Path $Repo).Path }
if (-not $Port) { $l = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0); $l.Start(); $Port = $l.LocalEndpoint.Port; $l.Stop() }
Set-Location (Join-Path $PSScriptRoot '..')
$a = if ($env:ALMA_E2E_FROM) { $env:ALMA_E2E_FROM } else { '0.0.1' }
$b = if ($env:ALMA_E2E_TO) { $env:ALMA_E2E_TO } else { '0.0.2' }
$t = Join-Path $env:TEMP ('alma-k2-nsis-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory $t | Out-Null
# The installer takes over Electron Alma's per-user install, so it keys
# itself by Electron's GUID.
$guid = '53efb302-dbc3-52a1-8bb5-041beae96976'
$uninstKey = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\$guid"
$swKey = "HKCU:\Software\$guid"
$runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
if (Test-Path $uninstKey) { Remove-Item -Recurse -Force $t; throw "an Alma is installed for this user ($uninstKey): not touching it" }
if (Test-Path $swKey) { Remove-Item -Recurse -Force $t; throw "$swKey exists: not touching it" }
$hadRun = $null -ne (Get-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue)
$links = @(
    (Join-Path ([Environment]::GetFolderPath('Desktop')) 'Alma.lnk'),
    (Join-Path ([Environment]::GetFolderPath('Programs')) 'Alma.lnk'))
$hadLinks = @($links | Where-Object { Test-Path $_ })
$urlBackup = Join-Path $t 'alma-url.reg'
$hadUrl = Test-Path 'HKCU:\Software\Classes\alma'
if ($hadUrl) { cmd /c "reg export HKCU\Software\Classes\alma `"$urlBackup`" /y >nul 2>&1" }
if ($hadUrl -and -not (Test-Path $urlBackup)) { throw 'could not export HKCU\Software\Classes\alma' }
$inst = Join-Path $t 'install\Alma'
$server = $null
function Fail($msg) { throw "FAIL: $msg" }
try {
    $extra = @()
    if (-not $Repo) {
        Copy-Item -Recurse 'scripts\z1-electron-fixture\minirepo' "$t\minirepo"
        Push-Location "$t\minirepo"
        npm install --no-audit --no-fund --loglevel=error
        if ($LASTEXITCODE) { Fail 'npm install (minirepo)' }
        Pop-Location
        $Repo = "$t\minirepo"
        $extra = @('-server-patches', 'none', '-vendor', 'none')
    }
    go build -o "$t\almapack.exe" ./cmd/almapack
    if ($LASTEXITCODE) { Fail 'go build' }
    & "$t\almapack.exe" -repo $Repo -version $a -out "$t\a" @extra
    if ($LASTEXITCODE) { Fail "almapack $a" }
    & "$t\almapack.exe" -repo $Repo -version $b -out "$t\b" @extra
    if ($LASTEXITCODE) { Fail "almapack $b" }
    & "$t\almapack.exe" -verify "$t\b\release"
    if ($LASTEXITCODE) { Fail 'verify' }
    $setupA = "$t\a\release\alma-$a-win-x64.exe"
    $setupB = "$t\b\release\alma-$b-win-x64.exe"
    if (-not (Select-String -Quiet -SimpleMatch "alma-$b-win-x64.exe" "$t\b\release\latest.yml")) { Fail 'latest.yml lists no installer' }

    Write-Host "== install $a silently into $inst"
    $p = Start-Process -FilePath $setupA -ArgumentList "/S /D=$inst" -Wait -PassThru
    if ($p.ExitCode) { Fail "installer exit code $($p.ExitCode)" }
    $exe = Get-ChildItem $inst -Filter *.exe | Where-Object { $_.Name -notmatch '^Uninstall' } | Select-Object -First 1 -ExpandProperty FullName
    if (-not $exe -or -not (Test-Path "$inst\Uninstall.exe")) { Fail 'no app or Uninstall.exe' }
    if ((Get-ItemProperty $uninstKey).DisplayVersion -ne $a) { Fail 'the uninstall entry is not at A' }

    # A static file server for B's release folder.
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
    $server = Start-Process node -ArgumentList "`"$t\serve.js`" `"$t\b\release`" $Port `"$t\http.log`"" -PassThru -WindowStyle Hidden
    Start-Sleep 1

    # ge1: an exit that is no normal quit (a crash, the end of the session)
    # installs nothing, as electron-updater installs from the quit event only.
    Write-Host "== ${a}: --self-test --update, exiting without a normal quit"
    $env:ALMA_SELFTEST_REPORT = "$t\noquit.json"
    $env:ALMA_SELFTEST_NO_QUIT = '1'
    $p = Start-Process -FilePath $exe -ArgumentList "--self-test --update http://127.0.0.1:$Port/" -Wait -PassThru
    Remove-Item Env:\ALMA_SELFTEST_NO_QUIT
    $nq = Get-Content "$t\noquit.json" -Raw | ConvertFrom-Json
    if ($p.ExitCode -or -not $nq.ok -or $nq.quit) { Get-Content "$t\noquit.json"; Fail 'the no-quit run' }
    Start-Sleep 5
    $work = @(Get-ChildItem -Force (Split-Path $inst) -Directory | Where-Object { $_.Name -like '.Alma.update-*' })
    if ($work.Count -or (Get-ItemProperty $uninstKey).DisplayVersion -ne $a) { Fail "installed without a normal quit: $((Get-ItemProperty $uninstKey).DisplayVersion), work $($work.Name)" }
    Write-Host "== not installed: the uninstall entry still says $a"

    Write-Host "== ${a}: --self-test --update http://127.0.0.1:$Port/"
    $env:ALMA_SELFTEST_REPORT = "$t\update.json"
    $p = Start-Process -FilePath $exe -ArgumentList "--self-test --update http://127.0.0.1:$Port/" -Wait -PassThru
    Get-Content "$t\update.json"
    $upd = Get-Content "$t\update.json" -Raw | ConvertFrom-Json
    if ($p.ExitCode -or -not $upd.ok) { Fail 'the update did not stage' }
    if ($upd.kind -ne 'nsis') { Fail "install kind $($upd.kind), not nsis" }
    if (-not $upd.quit) { Fail 'no normal quit marked' }

    # The helper runs B's installer once A has quit and removes its work
    # folder when the installer succeeded.
    $deadline = (Get-Date).AddMinutes(3)
    while ($true) {
        $work = @(Get-ChildItem -Force (Split-Path $inst) -Directory | Where-Object { $_.Name -like '.Alma.update-*' })
        $failed = $work | ForEach-Object { Join-Path $_.FullName 'failed' } | Where-Object { Test-Path $_ }
        if ($failed) { Fail ("helper: " + (Get-Content $failed)) }
        if ($work.Count -eq 0 -and (Get-ItemProperty $uninstKey).DisplayVersion -eq $b) { break }
        if ((Get-Date) -gt $deadline) { Fail "not updated: $((Get-ItemProperty $uninstKey).DisplayVersion), work $($work.Name)" }
        Start-Sleep -Milliseconds 500
    }
    Write-Host "== installed: the uninstall entry says $b"
    $left = @(Get-ChildItem -Force (Split-Path $inst) | Select-Object -ExpandProperty Name)
    if ($left.Count -ne 1) { Fail "left behind: $left" }

    Write-Host "== ${b}: --self-test"
    $env:ALMA_SELFTEST_REPORT = "$t\report.json"
    $env:HOME = "$t\home"
    $p = Start-Process -FilePath $exe -ArgumentList '--self-test' -Wait -PassThru
    $rep = Get-Content "$t\report.json" -Raw | ConvertFrom-Json
    if ($p.ExitCode -or -not $rep.ok -or $rep.version -ne $b) { Get-Content "$t\report.json"; Fail "the installed app is not a working $b" }
    Write-Host '== feed requests:'
    Get-Content "$t\http.log"
    Write-Host "PASS: NSIS $a -> $b"
} finally {
    if ($server) { Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue }
    if (Test-Path "$inst\Uninstall.exe") {
        $u = Start-Process -FilePath "$inst\Uninstall.exe" -ArgumentList "/S _?=$inst" -Wait -PassThru
        Write-Host "== uninstalled (exit $($u.ExitCode))"
    }
    Get-Process | Where-Object { $_.Path -and $_.Path.StartsWith($t, 'OrdinalIgnoreCase') } | Stop-Process -Force -ErrorAction SilentlyContinue
    foreach ($k in $uninstKey, $swKey) { if (Test-Path $k) { Remove-Item $k -Recurse -Force } }
    if (-not $hadRun) { Remove-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue }
    try {
        Get-NetFirewallApplicationFilter -ErrorAction Stop | Where-Object { $_.Program -and $_.Program.StartsWith($t, 'OrdinalIgnoreCase') } |
            Get-NetFirewallRule | ForEach-Object { Write-Host "removed firewall rule $($_.DisplayName)"; Remove-NetFirewallRule -Name $_.Name }
    } catch { Write-Host "firewall rules: $_" }
    foreach ($l in $links) { if ((Test-Path $l) -and ($hadLinks -notcontains $l)) { Remove-Item $l -Force } }
    Remove-Item 'HKCU:\Software\Classes\alma' -Recurse -Force -ErrorAction SilentlyContinue
    if ($hadUrl) {
        cmd /c "reg import `"$urlBackup`" >nul 2>&1"
        $cmdline = (Get-ItemProperty 'HKCU:\Software\Classes\alma\shell\open\command' -ErrorAction SilentlyContinue).'(default)'
        Write-Host "== restored HKCU\Software\Classes\alma: $cmdline"
    }
    Start-Sleep 1
    Remove-Item -Recurse -Force $t -ErrorAction SilentlyContinue
    $left = @()
    if (Test-Path $t) { $left += $t }
    foreach ($k in $uninstKey, $swKey) { if (Test-Path $k) { $left += $k } }
    foreach ($l in $links) { if ((Test-Path $l) -and ($hadLinks -notcontains $l)) { $left += $l } }
    if (-not $hadRun -and (Get-ItemProperty $runKey -Name 'me.cyberkiller1999.astra.desk' -ErrorAction SilentlyContinue)) { $left += 'Run\me.cyberkiller1999.astra.desk' }
    if ($left) { Write-Host "LEFT BEHIND: $($left -join '; ')" } else { Write-Host 'clean: no install, keys, shortcuts or temp folder left' }
}
