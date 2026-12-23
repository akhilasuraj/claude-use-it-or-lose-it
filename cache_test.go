package main

import (
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestCacheTallyComparesWithNoCaching(t *testing.T) {
	for _, c := range []struct {
		name          string
		model         string
		long          bool
		tally         tokenTally
		cost, noCache float64
		hit           float64
	}{
		{"mostly reads", "claude-opus-5-6", false, tokenTally{Requests: 1, Input: 1e6, Output: 1e6, CacheRead: 8e6, CacheWrite: 1e6}, 4 + 20 + 1.6 + 5, 40 + 20, 0.8},
		{"long prompts keep the long card", "claude-haiku-5-5", true, tokenTally{Requests: 1, Input: 1e6, CacheRead: 1e6}, 0.5 + 0.05, 1, 0.5},
		{"writes never read back cost more", "claude-sonnet-5", false, tokenTally{Requests: 1, CacheWrite: 1e6}, 2.5, 2, 0},
		{"no input at all", "claude-opus-5-6", false, tokenTally{Requests: 1, Output: 1e6}, 20, 20, 0},
		{"a model without a price is left out", "mystery-model", false, tokenTally{Requests: 1, CacheRead: 1e6}, 0, 0, 0},
	} {
		got := cacheTally(c.model, c.long, c.tally)
		if !near(got.Cost, c.cost) || !near(got.NoCache, c.noCache) || !near(got.hitRate(), c.hit) || !near(got.saved(), c.noCache-c.cost) {
			t.Errorf("%s: %+v, hit %v, saved %v; want cost %v, no cache %v, hit %v", c.name, got, got.hitRate(), got.saved(), c.cost, c.noCache, c.hit)
		}
	}
}

func TestSummaryAddsUpCacheUse(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	handleUsage(usageRecord("a", "claude-opus-5-6", now, pluginapi.UsageDetail{InputTokens: 1e6, CacheReadTokens: 9e6}))
	handleUsage(usageRecord("b", "claude-sonnet-5-6", now, pluginapi.UsageDetail{InputTokens: 10e6}))
	handleUsage(usageRecord("b", "mystery-model", now, pluginapi.UsageDetail{CacheReadTokens: 50e6}))
	handleUsage(usageRecord("a", "claude-opus-5-6", now.Add(-10*24*time.Hour), pluginapi.UsageDetail{CacheReadTokens: 80e6}))

	week := costs.summarize(now, 7*24*time.Hour)
	// The hit rate is weighted by tokens (9 of 20 million), not averaged over accounts.
	if !near(week.Cache.hitRate(), 0.45) || !near(week.Cache.saved(), 9*(4-0.2)) || !near(week.Cache.Cost, week.Cost.total()) {
		t.Fatalf("week = %+v", week.Cache)
	}
	for _, a := range week.Accounts {
		if want := map[string]float64{"a": 0.9, "b": 0}[a.Account]; !near(a.Cache.hitRate(), want) {
			t.Errorf("account %s hit rate = %v, want %v", a.Account, a.Cache.hitRate(), want)
		}
	}
	for _, m := range week.Models {
		if m.Model == "claude-opus-5-6" && !near(m.Cache.hitRate(), 0.9) {
			t.Errorf("Opus 5.6 hit rate = %v", m.Cache.hitRate())
		}
	}
	if month := costs.summarize(now, 30*24*time.Hour); !near(month.Cache.hitRate(), 0.89) {
		t.Errorf("month hit rate = %v, want 0.89", month.Cache.hitRate())
	}
}
