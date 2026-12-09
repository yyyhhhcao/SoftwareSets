package companion

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
)

// firewallRule is the inbound rule that lets TVs reach this program: on
// any network profile, as Windows 11 takes a new network for a public
// one, but only from the local subnet (#336). Windows asks about a
// program the first time it listens only if no rule names it, and the
// rule it then adds covers private networks alone; a dismissed prompt
// leaves block rules, which win over any allow rule.
const firewallRule = "MyDouyin 客厅伴侣"

// FirewallAllowed reports whether Windows Firewall lets TVs reach this
// program: firewallRule is there, and no inbound block rule names it.
// It needs no administrator rights.
func FirewallAllowed(ctx context.Context) (bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	out, err := runPowerShell(ctx, fmt.Sprintf(`$exe = %s
$rule = %s
$rules = @(Get-NetFirewallApplicationFilter -Program $exe -ErrorAction SilentlyContinue | Get-NetFirewallRule | Where-Object { $_.Direction -eq 'Inbound' -and $_.Enabled -eq 'True' })
if ($rules | Where-Object { $_.Action -eq 'Block' }) { 'blocked' }
elseif ($rules | Where-Object { $_.Action -eq 'Allow' -and ($_.DisplayName -eq $rule -or $_.Profile -eq 'Any') }) { 'allowed' }
else { 'missing' }`, psUTF8(exe), psUTF8(firewallRule)))
	if err != nil {
		return false, err
	}
	switch out {
	case "allowed":
		return true, nil
	case "blocked", "missing":
		return false, nil
	}
	return false, fmt.Errorf("companion: firewall check: %s", out)
}

// errFirewallDeclined is a UAC prompt the user said no to.
var errFirewallDeclined = errors.New("没有获得管理员授权")

// AllowFirewall adds firewallRule for this program, and removes the
// inbound block rules that name it, from a PowerShell run as
// administrator: Windows shows its UAC prompt for it.
func AllowFirewall(ctx context.Context) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	admin := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
try {
  $exe = %s
  $rule = %s
  Get-NetFirewallApplicationFilter -Program $exe -ErrorAction SilentlyContinue | Get-NetFirewallRule | Where-Object { $_.Direction -eq 'Inbound' -and $_.Action -eq 'Block' } | Remove-NetFirewallRule
  Get-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue | Remove-NetFirewallRule
  New-NetFirewallRule -DisplayName $rule -Direction Inbound -Action Allow -Program $exe -Profile Any -RemoteAddress LocalSubnet | Out-Null
  exit 0
} catch { exit 1 }`, psUTF8(exe), psUTF8(firewallRule))
	out, err := runPowerShell(ctx, fmt.Sprintf(`try {
  $ps = %s
  $p = Start-Process -FilePath $ps -Verb RunAs -WindowStyle Hidden -Wait -PassThru -ArgumentList '-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-EncodedCommand','%s'
  'exit ' + $p.ExitCode
} catch { 'declined' }`, psUTF8(powerShellPath()), encodePowerShell(admin)))
	if err != nil {
		return err
	}
	switch out {
	case "exit 0":
		return nil
	case "declined":
		return errFirewallDeclined
	}
	return fmt.Errorf("companion: adding the firewall rule: %s", out)
}

func powerShellPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
}

// runPowerShell runs script with no window and returns the last line it
// printed.
func runPowerShell(ctx context.Context, script string) (string, error) {
	cmd := exec.CommandContext(ctx, powerShellPath(), "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePowerShell(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	out, err := cmd.Output()
	lines := strings.Split(strings.TrimSpace(string(bytes.ReplaceAll(out, []byte("\r"), nil))), "\n")
	if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
		return last, nil
	}
	if err != nil {
		return "", fmt.Errorf("companion: PowerShell: %w", err)
	}
	return "", errors.New("companion: PowerShell printed nothing")
}

// psUTF8 decodes s from base64 inside PowerShell so Unicode smart quotes or
// unusual executable path characters cannot break literal quoting.
func psUTF8(s string) string {
	return "[System.Text.Encoding]::UTF8.GetString([System.Convert]::FromBase64String('" + base64.StdEncoding.EncodeToString([]byte(s)) + "'))"
}

func encodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, r := range u {
		b[2*i], b[2*i+1] = byte(r), byte(r>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}
