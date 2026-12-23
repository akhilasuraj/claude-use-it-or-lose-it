package main

import (
	"encoding/json"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestNormalizeModel(t *testing.T) {
	for in, want := range map[string]string{
		"claude-opus-4-8":                     "claude-opus-4-8",
		"Claude-Opus-4-5-20251101":            "claude-opus-4-5",
		"claude-opus-4-8[1m]":                 "claude-opus-4-8",
		"anthropic.claude-opus-4-5@20251101":  "claude-opus-4-5",
		"anthropic/claude-sonnet-4-5":         "claude-sonnet-4-5",
		"claude-sonnet-4-5-20250929-thinking": "claude-sonnet-4-5",
		"claude-sonnet-4-0":                   "claude-sonnet-4",
		"claude-opus-4-20250514":              "claude-opus-4",
	} {
		if got := normalizeModel(in); got != want {
			t.Errorf("normalizeModel(%q) = %q, want %q", in, got, want)
		}
	}
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestPriceTallyUsesListPrices(t *testing.T) {
	million := tokenTally{Requests: 1, Input: 1e6, Output: 1e6, CacheWrite: 1e6, CacheRead: 1e6}
	c, ok := priceTally("claude-opus-4-8", false, million)
	if !ok || !near(c.Input, 5) || !near(c.Output, 25) || !near(c.CacheWrite, 6.25) || !near(c.CacheRead, 0.5) {
		t.Fatalf("Opus 4.8 = %+v, %v", c, ok)
	}
	c, _ = priceTally("claude-opus-5-5", false, million)
	if !near(c.total(), 4+20+5+0.2) {
		t.Fatalf("Opus 5.5 total = %v", c.total())
	}
	c, ok = priceTally("claude-opus-5-6", false, million)
	if !ok || !near(c.Input, 4) || !near(c.Output, 20) || !near(c.CacheWrite, 5) || !near(c.CacheRead, 0.2) {
		t.Fatalf("Opus 5.6 = %+v, %v", c, ok)
	}
	c, ok = priceTally("claude-sonnet-5-6", false, million)
	if !ok || !near(c.Input, 2) || !near(c.Output, 10) || !near(c.CacheWrite, 2.5) || !near(c.CacheRead, 0.1) {
		t.Fatalf("Sonnet 5.6 = %+v, %v", c, ok)
	}
	c, _ = priceTally("claude-haiku-5-5", true, million)
	if !near(c.total(), 0.5+2.5+0.625+0.05) {
		t.Fatalf("Haiku 5.5 long total = %v", c.total())
	}
	if _, ok := priceTally("claude-3-opus", false, million); ok {
		t.Fatal("a model without a listed price must stay unpriced")
	}
}

func usageRecord(auth, model string, at time.Time, d pluginapi.UsageDetail) []byte {
	raw, _ := json.Marshal(pluginapi.UsageRecord{Provider: "claude", AuthID: auth, Model: model, RequestedAt: at, Detail: d})
	return raw
}

func TestServedRequestsAreTalliedPerPeriod(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Label: "A@example.com"}
	state.mu.Unlock()

	handleUsage(usageRecord("a", "claude-opus-4-8-20260101", now.Add(-time.Hour), pluginapi.UsageDetail{InputTokens: 1000, OutputTokens: 2000, CacheReadTokens: 100000, CacheCreationTokens: 4000}))
	handleUsage(usageRecord("a", "claude-opus-4-8", now.Add(-10*24*time.Hour), pluginapi.UsageDetail{InputTokens: 1e6}))
	handleUsage(usageRecord("a", "mystery-model", now.Add(-time.Hour), pluginapi.UsageDetail{InputTokens: 50}))
	failed, _ := json.Marshal(pluginapi.UsageRecord{Provider: "claude", AuthID: "a", Model: "claude-opus-4-8", RequestedAt: now, Failed: true, Detail: pluginapi.UsageDetail{InputTokens: 1e6}})
	handleUsage(failed)
	// A long Haiku 5.5 prompt (cache reads count toward its length) pays the higher card.
	handleUsage(usageRecord("a", "claude-haiku-5-5", now.Add(-time.Hour), pluginapi.UsageDetail{InputTokens: 10, CacheReadTokens: 200000}))

	week := costs.summarize(now, 7*24*time.Hour)
	wantWeek := (1000*5 + 2000*25 + 100000*0.5 + 4000*6.25 + 10*0.5 + 200000*0.05) / 1e6
	if !near(week.Cost.total(), wantWeek) || week.Tokens.Requests != 3 || week.Unpriced.Requests != 1 {
		t.Fatalf("week = %+v (total %v, want %v)", week, week.Cost.total(), wantWeek)
	}
	if len(week.Accounts) != 1 || week.Accounts[0].Account != "a@example.com" {
		t.Fatalf("accounts = %+v", week.Accounts)
	}
	month := costs.summarize(now, 30*24*time.Hour)
	if !near(month.Cost.total(), wantWeek+5) {
		t.Fatalf("month total = %v, want %v", month.Cost.total(), wantWeek+5)
	}
	if month.Models[0].Name != "Opus 4.8" {
		t.Fatalf("models = %+v", month.Models)
	}
}

func TestCostTalliesSurviveARestart(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	path := filepath.Join(t.TempDir(), costFile)
	costs.load(path)
	now := time.Now()
	handleUsage(usageRecord("x", "claude-sonnet-4-6", now, pluginapi.UsageDetail{OutputTokens: 1e6}))
	handleUsage(usageRecord("x", "claude-sonnet-4-6", now, pluginapi.UsageDetail{OutputTokens: 1e6}))
	costs.save()

	costs.mu.Lock()
	costs.accounts, costs.since = map[string]map[costKey]*tokenTally{}, time.Time{}
	costs.mu.Unlock()
	costs.load(path)
	sum := costs.summarize(now, 7*24*time.Hour)
	if !near(sum.Cost.total(), 30) || sum.Tokens.Requests != 2 || sum.Since.IsZero() {
		t.Fatalf("after reload = %+v", sum)
	}
}

func TestPageShowsAPIValue(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Label: "a@example.com"}
	state.mu.Unlock()
	handleUsage(usageRecord("a", "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6, OutputTokens: 1e5}))
	page := string(renderPage("", now))
	for _, want := range []string{`id="cost-7d"`, `id="cost-30d"`, `data-period="30d"`, "$7.50", "Opus 4.8"} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
	if !strings.Contains(string(renderPage("", now.Add(time.Minute))), "Counting started") {
		t.Error("a period that started before counting must say so")
	}
}

func TestFormatting(t *testing.T) {
	for v, want := range map[float64]string{0: "$0.00", 0.004: "&lt;$0.01", 1234.567: "$1,234.57", 12: "$12.00"} {
		if got := formatUSD(v); got != want {
			t.Errorf("formatUSD(%v) = %q, want %q", v, got, want)
		}
	}
	for n, want := range map[int64]string{950: "950", 12300: "12.3K", 999_960: "1M", 4_500_000: "4.5M", 1_200_000_000: "1.2B"} {
		if got := formatTokens(n); got != want {
			t.Errorf("formatTokens(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestPausedAccountIsListedAfterUsableOnes(t *testing.T) {
	now := time.Now()
	accounts := map[string]accountState{
		"soon":  {ID: "soon", Unavailable: true, Windows: map[string]usageWindow{"seven_day": {Utilization: 53, ResetsAt: now.Add(69 * time.Hour)}, "five_hour": {Utilization: 99}}},
		"later": {ID: "later", Windows: map[string]usageWindow{"seven_day": {Utilization: 25, ResetsAt: now.Add(95 * time.Hour)}}},
		"last":  {ID: "last", Windows: map[string]usageWindow{"seven_day": {Utilization: 17, ResetsAt: now.Add(134 * time.Hour)}}},
	}
	var cands []pluginapi.SchedulerAuthCandidate
	for id := range accounts {
		cands = append(cands, pluginapi.SchedulerAuthCandidate{ID: id, Provider: "claude"})
	}
	d := decide(cands, accounts, pluginConfig{}, true, now)
	var order []string
	for _, rc := range d.order {
		order = append(order, rc.id)
	}
	if strings.Join(order, ",") != "later,last,soon" || d.chosenID() != "later" || d.order[d.next].id != "last" {
		t.Fatalf("order %v, chosen %q", order, d.chosenID())
	}
	delete(accounts, "soon")
	a := accountState{ID: "soon", Windows: map[string]usageWindow{"seven_day": {Utilization: 53, ResetsAt: now.Add(69 * time.Hour)}}}
	accounts["soon"] = a
	if d := decide(cands, accounts, pluginConfig{}, true, now); d.chosenID() != "soon" {
		t.Fatalf("after the cooldown the soonest reset must lead again, got %q", d.chosenID())
	}
}

// A request served before the first listing after a start is counted under the credential
// ID, since the plugin does not know the account yet. The next listing must fold it into the
// account, or the page shows the account twice: once by e-mail, once by auth file name.
func TestCostsBeforeTheFirstListingJoinTheirAccount(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	e := entry("claude-1a2b3c-a@example.com.json")
	e.Label = "a@example.com"
	state.mu.Lock()
	state.accounts = map[string]accountState{}
	state.mu.Unlock()
	handleUsage(usageRecord(e.ID, "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6}))
	refreshWith(t, &fakeHost{entries: []pluginapi.HostAuthFileEntry{e}, usage: map[string]map[string]usageWindow{e.AuthIndex: roomWindows(now)}})
	handleUsage(usageRecord(e.ID, "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6}))
	sum := costs.summarize(now, 7*24*time.Hour)
	if len(sum.Accounts) != 1 || sum.Accounts[0].Account != "a@example.com" || sum.Accounts[0].Tokens.Requests != 2 {
		t.Fatalf("accounts = %+v; want both requests under a@example.com", sum.Accounts)
	}
}
