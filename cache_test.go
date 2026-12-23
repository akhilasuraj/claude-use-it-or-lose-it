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

// cacheCard renders the card for one model's usage over the last 7 days.
func cacheCard(model string, long bool, t tokenTally) string {
	c := cacheTally(model, long, t)
	var b bytes.Buffer
	renderCache(&b, costSummary{Cache: c, Models: []modelCost{{Model: model, Name: "Test model", Priced: c.prompt() > 0, Cache: c}}}, "last 7 days")
	return b.String()
}

func TestCacheCard(t *testing.T) {
	for _, c := range []struct {
		name    string
		model   string
		tally   tokenTally
		want    []string
		without []string
	}{
		{"savings", "claude-opus-5-6", tokenTally{Input: 1e6, Output: 1e6, CacheRead: 8e6, CacheWrite: 1e6},
			[]string{"$29.40", "saved", "49% less than without caching", "80%", "$30.60", "$60.00", "--w:51.0%", "--w:100.0%",
				"80% cache reads", "10% cache writes", "10% uncached", "read back about 8 times", "Test model 80%", "estimate"}, []string{"NaN"}},
		{"caching cost more than it saved", "claude-sonnet-5", tokenTally{CacheWrite: 1e6},
			[]string{"$0.50", "extra", "Caching cost more than it saved", "Nothing written to the cache was read back", "--w:80.0%"}, []string{"<small>saved", "less than without", "-$"}},
		{"no caching", "claude-opus-5-6", tokenTally{Input: 1e6},
			[]string{"No caching was used in the last 7 days"}, []string{"NaN", "read back", "$"}},
		{"reads of an earlier period's writes", "claude-opus-5-6", tokenTally{CacheRead: 1e6},
			[]string{"100%", "saved"}, []string{"NaN", "Inf", "read back"}},
		{"nearly all read", "claude-opus-5-6", tokenTally{Input: 3, CacheRead: 9997},
			[]string{"&gt;99.9%", "&lt;0.1% uncached"}, []string{"100% cache reads"}},
	} {
		got := cacheCard(c.model, false, c.tally)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: card lacks %q\n%s", c.name, w, got)
			}
		}
		for _, w := range c.without {
			if strings.Contains(got, w) {
				t.Errorf("%s: card must not have %q\n%s", c.name, w, got)
			}
		}
	}
	for name, got := range map[string]string{
		"nothing counted":      cacheCard("claude-opus-5-6", false, tokenTally{}),
		"output only":          cacheCard("claude-opus-5-6", false, tokenTally{Output: 1e6}),
		"only unpriced models": cacheCard("mystery-model", false, tokenTally{CacheRead: 1e6}),
	} {
		if got != "" {
			t.Errorf("%s: want no card, got %s", name, got)
		}
	}
}

func TestPageShowsCacheSavings(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	handleUsage(usageRecord("a", "claude-opus-5-6", now, pluginapi.UsageDetail{InputTokens: 1e6, CacheReadTokens: 9e6}))
	page := string(renderPage("", now))
	if n := strings.Count(page, "Cache savings</h3>"); n != len(costPeriods) {
		t.Errorf("%d cards, want one per period", n)
	}
	if !strings.Contains(page, "90% cache hits · $34.20 saved") {
		t.Error("the account card lacks its hit rate and savings")
	}
}
