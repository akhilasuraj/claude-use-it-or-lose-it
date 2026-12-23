package main

import (
	"bytes"
	"fmt"
	"html"
	"math"
)

// The cache savings card answers "how well does prompt caching work, and what would these
// requests have cost without it?". Both answers come from the token tallies of cost.go.

// cacheStats is the prompt caching of some usage. It covers only models with a known price,
// so the hit rate and the dollar amounts describe the same tokens.
type cacheStats struct {
	Input, Read, Write int64   // prompt tokens: uncached, read from the cache, written to it
	Cost               float64 // API price as used, output included
	NoCache            float64 // API price had every prompt token been plain input
}

// cacheTally works out the caching of one model's usage. Without caching, tokens read from or
// written to the cache would have been sent as input; the output would have been the same.
func cacheTally(model string, long bool, t tokenTally) cacheStats {
	used, ok := priceTally(model, long, t)
	if !ok {
		return cacheStats{}
	}
	plain, _ := priceTally(model, long, tokenTally{Input: t.Input + t.CacheRead + t.CacheWrite, Output: t.Output})
	return cacheStats{Input: t.Input, Read: t.CacheRead, Write: t.CacheWrite, Cost: used.total(), NoCache: plain.total()}
}

func (c *cacheStats) add(o cacheStats) {
	c.Input += o.Input
	c.Read += o.Read
	c.Write += o.Write
	c.Cost += o.Cost
	c.NoCache += o.NoCache
}

// prompt is every token sent to the model, cached or not.
func (c cacheStats) prompt() int64 { return c.Input + c.Read + c.Write }

// hitRate is the share of prompt tokens read from the cache, 0 to 1.
func (c cacheStats) hitRate() float64 { return share(c.Read, c.prompt()) }

// saved is what caching saved. It is negative when cache writes, which cost more than plain
// input, were not read back often enough to pay off.
func (c cacheStats) saved() float64 { return c.NoCache - c.Cost }

func share(part, whole int64) float64 {
	if whole <= 0 {
		return 0
	}
	return float64(part) / float64(whole)
}

const cacheCSS = `
.cache{margin-top:14px;padding:18px 20px;border-radius:28px;background:var(--glass);border:1px solid var(--line)}
.cache h3{margin:0 0 8px;font-size:16px;line-height:1.3}
.cache p{margin:0}
.cache-top{display:flex;flex-wrap:wrap;gap:10px 28px;justify-content:space-between}
.cache-num{font-size:clamp(22px,5vw,30px);font-weight:800;line-height:1.15;letter-spacing:-.02em;font-variant-numeric:tabular-nums}
.cache-num small{font-size:15px;font-weight:700;letter-spacing:0}
.cache-bars{display:grid;grid-template-columns:max-content 1fr max-content;gap:8px 12px;align-items:center;margin:16px 0 14px}
.cache-bars div,.cache-bars dd{display:contents}
.cache-bars dt{font-size:13px;color:var(--muted)}
.cache-bars dd span{font-weight:700;text-align:right;font-variant-numeric:tabular-nums}
.cache-bars i{display:block;height:12px;width:var(--w);min-width:4px;border-radius:999px;background:var(--liquid-ok)}
.cache-bars .plain i{background:var(--lavender)}
.cache .chips{justify-content:flex-start;align-items:center}
.cache .meta+.meta{margin-top:2px}
`

// renderCache writes the cache savings card of one period. Without any prompt tokens of a
// priced model there is nothing to show, so it writes nothing.
func renderCache(b *bytes.Buffer, sum costSummary, period string) {
	c := sum.Cache
	if c.prompt() == 0 {
		return
	}
	b.WriteString(`<div class="cache"><h3>Cache savings</h3>`)
	defer b.WriteString(`</div>`)
	if c.Read+c.Write == 0 {
		fmt.Fprintf(b, `<p class="meta">No caching was used in the %s.</p>`, period)
		return
	}
	word, note := "saved", formatShare(c.saved()/c.NoCache)+" less than without caching"
	if c.saved() < 0 {
		word, note = "extra", "Caching cost more than it saved"
	}
	fmt.Fprintf(b, `<div class="cache-top"><p><span class="cache-num">%s <small>%s</small></span><br><span class="meta">%s</span></p>`, formatUSD(math.Abs(c.saved())), word, note)
	fmt.Fprintf(b, `<p><span class="cache-num">%s</span><br><span class="meta">cache hit rate</span></p></div>`, formatShare(c.hitRate()))

	most := max(c.Cost, c.NoCache)
	b.WriteString(`<dl class="cache-bars">`)
	for _, bar := range []struct {
		class, name string
		usd         float64
	}{{"cached", "With caching", c.Cost}, {"plain", "Without caching", c.NoCache}} {
		fmt.Fprintf(b, `<div class="%s"><dt>%s</dt><dd><i style="--w:%.1f%%" aria-hidden="true"></i><span>%s</span></dd></div>`, bar.class, bar.name, 100*bar.usd/most, formatUSD(bar.usd))
	}
	b.WriteString(`</dl>`)

	fmt.Fprintf(b, `<p class="meta">Input tokens: %s cache reads · %s cache writes · %s uncached</p>`,
		formatShare(share(c.Read, c.prompt())), formatShare(share(c.Write, c.prompt())), formatShare(share(c.Input, c.prompt())))
	switch {
	case c.Write > 0 && c.Read == 0:
		b.WriteString(`<p class="meta">Nothing written to the cache was read back.</p>`)
	case c.Write > 0:
		times := trimZero(float64(c.Read)/float64(c.Write)) + " times"
		if times == "1 times" {
			times = "once"
		}
		fmt.Fprintf(b, `<p class="meta">Each token written to the cache was read back about %s.</p>`, times)
	}
	b.WriteString(`<p class="meta">An estimate at list prices. 1-hour cache writes cost more than assumed here, so real savings can be a little lower.</p>`)

	b.WriteString(`<div class="chips"><span class="meta">Hit rate by model</span>`)
	for _, m := range sum.Models {
		if m.Cache.prompt() > 0 {
			fmt.Fprintf(b, `<span class="chip">%s %s</span>`, html.EscapeString(m.Name), formatShare(m.Cache.hitRate()))
		}
	}
	b.WriteString(`</div>`)
}

// formatShare writes a share of 1 as a percentage with at most one decimal. Values next to
// 0% and 100% are not rounded onto them.
func formatShare(v float64) string {
	switch {
	case v > 0 && v < 0.001:
		return "&lt;0.1%"
	case v < 1 && v > 0.999:
		return "&gt;99.9%"
	}
	return trimZero(100*v) + "%"
}
