package mobilerelay

// B96: POST /api/mobile-relay/lan-firewall/allow, LanDirectServer.
// allowThroughFirewall (electron/lan-direct-server.ts): on Windows, the
// UAC-elevated PowerShell that adds the "Duruo LAN direct" Allow rule, then
// the check script again. LAN direct itself (its listener, which port, and
// the firewall it found at start) is Node's, asked through FirewallBridge.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// FirewallBridge is nodebridge.Client.LanFirewall: op "state" and op
// "set" (args instance, found).
type FirewallBridge func(ctx context.Context, op string, args *jsonx.Object) (*jsonx.Object, error)

// windowsRuleName is WINDOWS_RULE_NAME.
const windowsRuleName = "Duruo LAN direct"

// psString is psString: a single-quoted PowerShell literal.
func psString(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }

// windowsFirewallCheckScript is windowsFirewallCheckScript(exe, port).
func windowsFirewallCheckScript(exe, port string) string {
	return `$ErrorActionPreference = 'SilentlyContinue'
$exe = ` + psString(exe) + `
$port = '` + port + `'
$cats = @(Get-NetConnectionProfile | ForEach-Object { $c = "$($_.NetworkCategory)"; if ($c -eq 'DomainAuthenticated') { 'Domain' } else { $c } })
$on = @(Get-NetFirewallProfile -PolicyStore ActiveStore | Where-Object { "$($_.Enabled)" -eq 'True' -and "$($_.DefaultInboundAction)" -ne 'Allow' } | ForEach-Object { "$($_.Name)" })
$need = @($cats | Where-Object { $on -contains $_ } | Select-Object -Unique)
if ($need.Count -eq 0) { 'ok'; exit 0 }
# Without admin rights some Windows builds deny reading the rules ("Access is
# denied"); silently that would look like "no Allow rule". Say we can't tell.
try { $null = Get-NetFirewallRule -PolicyStore ActiveStore -ErrorAction Stop | Select-Object -First 1 } catch { 'unknown'; exit 0 }
$cand = @(Get-NetFirewallApplicationFilter -PolicyStore ActiveStore | Where-Object { $_.Program -ieq $exe } | Get-NetFirewallRule -PolicyStore ActiveStore)
$cand += @(Get-NetFirewallPortFilter -PolicyStore ActiveStore | Where-Object { @($_.LocalPort) -contains $port } | Get-NetFirewallRule -PolicyStore ActiveStore)
$rules = @()
foreach ($r in $cand) {
    if ("$($r.Enabled)" -ne 'True' -or "$($r.Direction)" -ne 'Inbound') { continue }
    $pf = $r | Get-NetFirewallPortFilter
    $af = $r | Get-NetFirewallApplicationFilter
    if (@('TCP', 'Any') -notcontains "$($pf.Protocol)") { continue }
    $lp = @($pf.LocalPort)
    if ($lp -notcontains 'Any' -and $lp -notcontains $port) { continue }
    if ("$($af.Program)" -ne 'Any' -and $af.Program -ine $exe) { continue }
    $rules += $r
}
foreach ($p in $need) {
    $hit = @($rules | Where-Object { $s = "$($_.Profile)"; $s -eq 'Any' -or $s -match $p })
    $allow = @($hit | Where-Object { "$($_.Action)" -eq 'Allow' })
    $block = @($hit | Where-Object { "$($_.Action)" -eq 'Block' })
    if ($allow.Count -eq 0 -or $block.Count -gt 0) { 'blocked'; exit 0 }
}
# Our own rule from before it took the tailnet in: LocalSubnet only, so a
# phone on this Mac's tailnet is dropped while the LAN gets through.
$ts = @(Get-NetIPAddress -AddressFamily IPv4 | Where-Object { "$($_.IPAddress)" -match '^100[.](6[4-9]|[7-9][0-9]|1[01][0-9]|12[0-7])[.]' })
$own = @($rules | Where-Object { "$($_.DisplayName)" -eq ` + psString(windowsRuleName) + ` -and "$($_.Action)" -eq 'Allow' })
if ($ts.Count -gt 0 -and $own.Count -gt 0) {
    $ra = @($rules | Where-Object { "$($_.Action)" -eq 'Allow' } | Get-NetFirewallAddressFilter | ForEach-Object { @($_.RemoteAddress) })
    if (-not @($ra | Where-Object { "$_" -eq 'Any' -or "$_" -like '100.64.0.0/*' })) { 'stale'; exit 0 }
}
'ok'
`
}

// windowsFirewallAllowScript is windowsFirewallAllowScript(exe, port).
func windowsFirewallAllowScript(exe, port string) string {
	return `$ErrorActionPreference = 'Stop'
$exe = ` + psString(exe) + `
Get-NetFirewallApplicationFilter | Where-Object { $_.Program -ieq $exe } | Get-NetFirewallRule | Where-Object { "$($_.Direction)" -eq 'Inbound' -and "$($_.Action)" -eq 'Block' } | Disable-NetFirewallRule
Get-NetFirewallRule -DisplayName ` + psString(windowsRuleName) + ` -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName ` + psString(windowsRuleName) + ` -Direction Inbound -Action Allow -Protocol TCP -LocalPort ` + port + ` -Program $exe -Profile Any -RemoteAddress LocalSubnet,100.64.0.0/10 | Out-Null
`
}

// windowsFirewallUacScript is windowsFirewallUacScript(exe, port).
func windowsFirewallUacScript(exe, port string) string {
	inner := encodePowerShell(windowsFirewallAllowScript(exe, port))
	return `try { $p = Start-Process -FilePath powershell.exe -Verb RunAs -Wait -PassThru -WindowStyle Hidden -ErrorAction Stop -ArgumentList '-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-EncodedCommand','` + inner + `' } catch { 'ALMA_UAC_DECLINED'; exit 2 }
exit $p.ExitCode
`
}

// encodePowerShell is Buffer.from(script, 'utf16le').toString('base64').
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(units))
	for i, u := range units {
		b[2*i], b[2*i+1] = byte(u), byte(u>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// runPowerShell is runPowerShell(script, timeout): ok is execFile's
// !error (a non-zero exit, the timeout's kill, a spawn failure).
var runPowerShell = func(ctx context.Context, script string, timeout time.Duration) (ok bool, stdout string) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", encodePowerShell(script))
	cmd.WaitDelay = 2 * time.Second
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return err == nil, jsonx.DecodeUTF8(out.Bytes())
}

// goos is runtime.GOOS (tests swap it).
var goos = runtime.GOOS

// detectWindowsFirewall is detectWindowsFirewall(exe, port).
func detectWindowsFirewall(ctx context.Context, exe, port string) bool {
	return windowsFirewallState(ctx, exe, port) == "blocked"
}

// allowThroughWindowsFirewall is allowThroughWindowsFirewall(exe, port).
func allowThroughWindowsFirewall(ctx context.Context, exe, port string) error {
	if goos != "windows" {
		return errors.New("Windows only")
	}
	ok, out := runPowerShell(ctx, windowsFirewallUacScript(exe, port), 5*time.Minute)
	if strings.Contains(out, "ALMA_UAC_DECLINED") {
		return errors.New("cancelled")
	}
	if !ok {
		return errors.New("Could not add the Windows Firewall rule")
	}
	return nil
}

type lanTarget struct {
	port, execPath string
	instance       any
}

func (s *Service) lanState(ctx context.Context) (*lanTarget, error) {
	st, err := s.Firewall(ctx, "state", nil)
	if err != nil {
		return nil, err
	}
	if st.Val("running") != true {
		return nil, nil
	}
	port, ok1 := st.Val("port").(float64)
	exe, ok2 := st.Val("execPath").(string)
	if !ok1 || !ok2 {
		return nil, errors.New("lan-firewall: bad state")
	}
	return &lanTarget{port: jsonx.FormatNumber(port), execPath: exe, instance: st.Val("instance")}, nil
}

func (s *Service) lanFirewallAllow(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	ctx := context.WithoutCancel(r.Context())
	t, err := s.lanState(ctx)
	if err != nil {
		return httpx.ErrDefer // nothing has run yet
	}
	if t == nil {
		err = errors.New("LAN direct is not running")
	} else {
		err = allowThroughWindowsFirewall(ctx, t.execPath, t.port)
	}
	if err != nil {
		status := http.StatusInternalServerError
		if err.Error() == "cancelled" {
			status = http.StatusConflict
		}
		httpx.Error(w, r, status, err.Error())
		return nil
	}
	// recheckFirewall: the server running now, if it is still the one
	// checked once the check is done.
	blocked := false
	if t, err = s.lanState(ctx); err == nil && t != nil {
		found := detectWindowsFirewall(ctx, t.execPath, t.port)
		args := jsonx.NewObject()
		args.Set("instance", t.instance)
		if found {
			args.Set("found", "windows")
		} else {
			args.Set("found", nil)
		}
		set, err := s.Firewall(ctx, "set", args)
		// A bridge failure here (the rule is in): what the check saw.
		blocked = found && (err != nil || set.Val("stored") == true)
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("blocked", blocked)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
