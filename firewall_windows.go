//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
)

// psQuote writes s as a single-quoted PowerShell string.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// psEncode encodes a script for powershell -EncodedCommand, which avoids every quoting issue.
func psEncode(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// runPowerShell runs a script without opening a console window.
func runPowerShell(ctx context.Context, script string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand", psEncode(script))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return cmd.Output()
}

// checkFirewall reads, without administrator rights, the category of the network ip is on and
// the enabled inbound rules for CLIProxyAPI's program.
func checkFirewall(ip string) (fwReport, error) {
	exe, err := os.Executable()
	if err != nil {
		return fwReport{}, err
	}
	script := `$ErrorActionPreference='SilentlyContinue'
$p=` + psQuote(exe) + `
$cat=[string](Get-NetIPAddress -IPAddress ` + psQuote(ip) + ` | Get-NetConnectionProfile | Select-Object -First 1).NetworkCategory
$rules=@(Get-NetFirewallApplicationFilter -Program $p | Get-NetFirewallRule | Where-Object { [string]$_.Enabled -eq 'True' -and [string]$_.Direction -eq 'Inbound' } | ForEach-Object {
  $pf = $_ | Get-NetFirewallPortFilter
  [pscustomobject]@{Action=[string]$_.Action;Profile=[string]$_.Profile;Protocol=[string]$pf.Protocol;LocalPort=(@($pf.LocalPort) -join ',')}
})
[pscustomobject]@{Category=$cat;Rules=$rules} | ConvertTo-Json -Compress -Depth 4`
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := runPowerShell(ctx, script)
	if err != nil {
		return fwReport{}, err
	}
	var r fwReport
	if err := json.Unmarshal(out, &r); err != nil {
		return fwReport{}, fmt.Errorf("read firewall check: %w", err)
	}
	return r, nil
}

// allowFirewall shows the Windows administrator prompt and, if the user agrees, adds an inbound
// rule for CLIProxyAPI's program on the phone port, open to the local network only, and turns
// off the block rules Windows makes when someone clicks Cancel on its own prompt.
func allowFirewall(port int) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	elevated := `$p=` + psQuote(exe) + `
Get-NetFirewallRule -DisplayName ` + psQuote(firewallRuleName) + ` -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName ` + psQuote(firewallRuleName) + ` -Description ` + psQuote("Lets phones on the local network open the Use It or Lose It phone page.") + ` -Direction Inbound -Program $p -Protocol TCP -LocalPort ` + fmt.Sprint(port) + ` -RemoteAddress LocalSubnet -Profile Any -Action Allow | Out-Null
Get-NetFirewallApplicationFilter -Program $p | Get-NetFirewallRule | Where-Object { [string]$_.Direction -eq 'Inbound' -and [string]$_.Action -eq 'Block' -and [string]$_.Enabled -eq 'True' } | Disable-NetFirewallRule`
	launcher := `$ErrorActionPreference='Stop'
Start-Process -FilePath powershell.exe -Verb RunAs -WindowStyle Hidden -Wait -ArgumentList '-NoProfile','-NonInteractive','-ExecutionPolicy','Bypass','-EncodedCommand',` + psQuote(psEncode(elevated))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if _, err := runPowerShell(ctx, launcher); err != nil {
		return fmt.Errorf("administrator prompt: %w", err)
	}
	return nil
}
