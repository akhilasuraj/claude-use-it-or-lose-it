package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// TestWritePreview renders the status page with sample data when UIOL_PREVIEW is set to an
// output path. Used only for visual checks: UIOL_PREVIEW=out.html go test -run TestWritePreview
func TestWritePreview(t *testing.T) {
	out := os.Getenv("UIOL_PREVIEW")
	if out == "" {
		t.Skip("UIOL_PREVIEW not set")
	}
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{
		"a": {ID: "a", Label: "alex@example.com", Priority: 0, FetchedAt: now.Add(-9 * time.Second), Windows: map[string]usageWindow{
			"seven_day": {Utilization: 33, ResetsAt: now.Add(7 * time.Hour)},
			"five_hour": {Utilization: 59, ResetsAt: now.Add(48 * time.Minute)}}},
		"b": {ID: "b", Label: "sam.longer-address@example.org", Priority: -17, FetchedAt: now.Add(-8 * time.Second), Windows: map[string]usageWindow{
			"seven_day": {Utilization: 76, ResetsAt: now.Add(83 * time.Hour)},
			"five_hour": {Utilization: 0}}},
		"c": {ID: "c", Label: "jo@example.net", Priority: -27, FetchedAt: now.Add(-8 * time.Second), Windows: map[string]usageWindow{
			"seven_day": {Utilization: 100, ResetsAt: now.Add(30 * time.Hour)},
			"five_hour": {Utilization: 94, ResetsAt: now.Add(3 * time.Hour)}}},
		"d": {ID: "d", Label: "kim@example.com", Priority: 5, Error: "usage endpoint returned HTTP 401", Problem: problemUnauthorized, FailCount: 2},
	}
	state.lastRun = now.Add(-3 * time.Minute)
	state.nextRun = now.Add(27 * time.Minute)
	state.mu.Unlock()
	stats.record("a")
	stats.record("a")
	stats.recordServed("a")
	stats.recordServed("a")
	stats.recordServed("a")
	state.mu.Lock()
	d := state.accounts["d"]
	d.LoginExpired = true
	state.accounts["d"] = d
	state.mu.Unlock()
	// Synthetic history: a daytime-heavy pattern over the current cycle of each account.
	history.mu.Lock()
	history.accounts = map[string][]sample{}
	history.mu.Unlock()
	for _, acc := range snapshotAccounts() {
		w, ok := acc.Windows["seven_day"]
		if !ok || w.ResetsAt.IsZero() {
			continue
		}
		start := w.ResetsAt.Add(-7 * 24 * time.Hour)
		elapsed := now.Sub(start)
		for t := start; t.Before(now); t = t.Add(30 * time.Minute) {
			f := float64(t.Sub(start)) / float64(elapsed)
			pct := w.Utilization * f * f * (3 - 2*f)
			a := acc
			a.Windows = map[string]usageWindow{"seven_day": {Utilization: pct, ResetsAt: w.ResetsAt}}
			history.add(a, t)
		}
	}
	// Synthetic API usage: Opus for two accounts, some Sonnet and Haiku, over the last 12 days.
	for h := 0; h < 12*24; h += 3 {
		at := now.Add(-time.Duration(h) * time.Hour)
		handleUsage(usageRecord("a", "claude-opus-4-8", at, pluginapi.UsageDetail{InputTokens: 9000, OutputTokens: 30000, CacheReadTokens: 2_400_000, CacheCreationTokens: 120000}))
		if h%2 == 0 {
			handleUsage(usageRecord("b", "claude-sonnet-4-6", at, pluginapi.UsageDetail{InputTokens: 4000, OutputTokens: 12000, CacheReadTokens: 900_000, CacheCreationTokens: 40000}))
			handleUsage(usageRecord("b", "claude-haiku-4-5-20251001", at, pluginapi.UsageDetail{InputTokens: 20000, OutputTokens: 1500}))
		}
	}
	costs.mu.Lock()
	costs.since = now.Add(-12 * 24 * time.Hour)
	costs.mu.Unlock()
	if os.Getenv("UIOL_SHADOW") != "" {
		currentConfig.Store(pluginConfig{Shadow: true})
	}
	if os.Getenv("UIOL_PHONE") != "" {
		// The phone section with a demo address, and the phone page as the phone shows it.
		currentConfig.Store(pluginConfig{PhoneAccess: true, HistoryDir: t.TempDir()})
		lanAddresses = func() []string { return []string{"192.168.1.23"} }
		phoneSrv.mu.Lock()
		phoneSrv.listening, phoneSrv.port = true, defaultPhonePort
		phoneSrv.mu.Unlock()
		t.Cleanup(func() {
			lanAddresses = findLANAddresses
			phoneSrv.mu.Lock()
			phoneSrv.listening, phoneSrv.port = false, 0
			phoneSrv.mu.Unlock()
		})
		if os.Getenv("UIOL_FW") != "" {
			firewall.mu.Lock()
			firewall.state, firewall.ip, firewall.port, firewall.at = fwMissing, "192.168.1.23", defaultPhonePort, now
			firewall.mu.Unlock()
		}
		var app bytes.Buffer
		app.WriteString(`<main id="app">`)
		renderApp(&app, "", now, true)
		app.WriteString(`</main>`)
		shell := string(renderPhoneShell())
		start := strings.Index(shell, `<main id="app">`)
		phonePage := shell[:start] + app.String() + `</body></html>`
		if err := os.WriteFile(strings.TrimSuffix(out, ".html")+"-phone.html", []byte(phonePage), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(out, renderPage("", now), 0o644); err != nil {
		t.Fatal(err)
	}
}
