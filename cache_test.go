package main

import (
	"bytes"
	"strings"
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
	if month := costs.summarize(now, 30*24*time.Hour); !near(month.Cache.hitRate(), 0.89) {
		t.Errorf("month hit rate = %v, want 0.89", month.Cache.hitRate())
	}
}

func TestCacheLine(t *testing.T) {
	const opus = "claude-opus-5-6"
	for _, c := range []struct {
		name, model string
		tally       tokenTally
		want        string
	}{
		{"savings", opus, tokenTally{Input: 1e6, Output: 1e6, CacheRead: 8e6, CacheWrite: 1e6},
			`<p class="cost-cache"><span><b>80%</b> cache hit rate</span><span><b>$29.40</b> saved by caching</span><span><b>$60.00</b> without caching</span></p>`},
		{"caching cost more than it saved", "claude-sonnet-5", tokenTally{CacheWrite: 1e6},
			`<p class="cost-cache"><span><b>0%</b> cache hit rate</span><span><b>$0.50</b> extra spent on caching</span><span><b>$2.00</b> without caching</span></p>`},
		{"nearly all read", opus, tokenTally{Input: 3e2, CacheRead: 9997e2},
			`<p class="cost-cache"><span><b>&gt;99.9%</b> cache hit rate</span><span><b>$3.80</b> saved by caching</span><span><b>$4.00</b> without caching</span></p>`},
		{"no caching", opus, tokenTally{Input: 1e6}, `<p class="cost-cache"><span>No caching used</span></p>`},
		{"nothing counted", opus, tokenTally{}, ""},
		{"output only", opus, tokenTally{Output: 1e6}, ""},
		{"only unpriced models", "mystery-model", tokenTally{CacheRead: 1e6}, ""},
	} {
		var b bytes.Buffer
		renderCacheLine(&b, cacheTally(c.model, false, c.tally))
		if got := b.String(); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestPriceCardShowsCacheLine(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	handleUsage(usageRecord("a", "claude-opus-5-6", now, pluginapi.UsageDetail{InputTokens: 1e6, CacheReadTokens: 9e6}))
	page := string(renderPage("", now))
	if n := strings.Count(page, `<b>90%</b> cache hit rate</span><span><b>$34.20</b> saved by caching`); n != len(costPeriods) {
		t.Errorf("%d cache lines, want one per period", n)
	}
}
