package main

import (
	"bytes"
	"fmt"
	"html"
	"math"
	"strconv"
	"strings"
	"time"
)

// costCSS styles the API value section. Only the period picked in the switch is shown; the
// rule is pure CSS, so a page update never flashes the other period.
var costCSS = func() string {
	var b strings.Builder
	b.WriteString(`
.costs{margin-top:30px}
.cost-head{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:10px;margin:0 6px 4px}
.cost-head h2{font-size:20px;line-height:1.3;letter-spacing:-.01em;margin:0}
.costs>p{margin:0 6px 12px;color:var(--muted);font-size:13px}
.seg{display:inline-flex;gap:2px;margin:0;padding:3px;border:1px solid var(--line);border-radius:999px;background:var(--glass)}
.seg label{position:relative;padding:5px 12px;border-radius:999px;font-size:13px;font-weight:700;cursor:pointer;color:var(--muted)}
.seg input{position:absolute;inset:0;margin:0;opacity:0;cursor:pointer;border-radius:inherit}
.seg label:has(input:checked){background:var(--lavender);color:#2b2540}
.seg label:has(input:focus-visible){outline:3px solid var(--focus);outline-offset:2px}
.cost-total{display:flex;flex-wrap:wrap;gap:14px 28px;align-items:flex-end;justify-content:space-between;padding:18px 20px;border-radius:28px;
  background:var(--glass);border:1px solid var(--line);box-shadow:0 18px 40px -24px var(--shadow)}
.cost-big{display:block;font-size:clamp(28px,6vw,40px);font-weight:800;line-height:1.1;letter-spacing:-.02em;font-variant-numeric:tabular-nums}
.cost-split{display:grid;grid-template-columns:repeat(4,auto);gap:2px 18px;margin:0}
.cost-split div{display:flex;flex-direction:column}
.cost-split dt{font-size:11px;font-weight:800;letter-spacing:.05em;text-transform:uppercase;color:var(--muted)}
.cost-split dd{margin:0;font-weight:700;font-variant-numeric:tabular-nums}
.cost-total .chips{flex-basis:100%;margin-top:0;justify-content:flex-start}
.cost-note{margin:10px 6px 0;color:var(--muted);font-size:13px}
.cost-cards{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(100%,260px),1fr));gap:14px;margin-top:14px;padding:0;list-style:none}
.cost-card{padding:14px 16px;border-radius:24px;background:var(--glass);border:1px solid var(--line)}
.cost-card .name{font-weight:700;overflow-wrap:anywhere}
.cost-card .amount{display:block;font-size:22px;font-weight:800;font-variant-numeric:tabular-nums;margin-top:2px}
.cost-card ul{margin:8px 0 0;padding:8px 0 0;list-style:none;border-top:1px solid var(--line);font-size:13px}
.cost-card li{display:flex;justify-content:space-between;gap:10px}
.cost-card li span:last-child{font-variant-numeric:tabular-nums;font-weight:600}
@container (width < 520px){.cost-split{grid-template-columns:repeat(2,auto)}}
.cost-wrap{container-type:inline-size}
.more{margin-top:14px}
.more>summary{list-style:none;width:max-content;max-width:100%;margin-left:6px}
.more>summary::-webkit-details-marker{display:none}
.more[open] .more-closed,.more:not([open]) .more-open{display:none}
.more .chev{width:16px;height:16px}
.more[open]>summary .chev{rotate:90deg}
.more .cost-cards{margin-top:12px}
`)
	for _, p := range costPeriods {
		fmt.Fprintf(&b, ".costs:has(input[value=\"%s\"]:checked) .cost-period:not([data-period=\"%s\"]){display:none}\n", p.Key, p.Key)
	}
	return b.String()
}()

// renderCosts writes the API value section: what the requests sent through the proxy would
// have cost on the Claude API, over each period of the switch.
func renderCosts(b *bytes.Buffer, now time.Time) {
	b.WriteString(`<section class="costs" aria-labelledby="cost-title"><div class="cost-head"><h2 id="cost-title">API value</h2>`)
	b.WriteString(`<fieldset class="seg"><legend class="sr-only">Period</legend>`)
	for i, p := range costPeriods {
		checked := ""
		if i == 0 {
			checked = " checked"
		}
		fmt.Fprintf(b, `<label><input type="radio" id="cost-%s" name="cost-period" value="%s"%s>%s</label>`, p.Key, p.Key, checked, p.Label)
	}
	b.WriteString(`</fieldset></div>`)
	b.WriteString(`<p>What the requests sent through this proxy would have cost at Claude API list prices.</p>`)
	for _, p := range costPeriods {
		sum := costs.summarize(now, p.Span)
		fmt.Fprintf(b, `<div class="cost-period cost-wrap" data-period="%s">`, p.Key)
		renderCostPeriod(b, sum, p.Label)
		b.WriteString(`</div>`)
	}
	b.WriteString(`</section>`)
}

func renderCostPeriod(b *bytes.Buffer, sum costSummary, label string) {
	period := strings.ToLower(label)
	b.WriteString(`<div class="cost-total"><div>`)
	fmt.Fprintf(b, `<span class="cost-big">%s</span>`, formatUSD(sum.Cost.total()))
	fmt.Fprintf(b, `<span class="meta">%s · %s tokens</span></div>`, plural(sum.Tokens.Requests, "request"), formatTokens(sum.Tokens.tokens()))
	b.WriteString(`<dl class="cost-split">`)
	for _, part := range []struct {
		name string
		usd  float64
	}{{"Input", sum.Cost.Input}, {"Output", sum.Cost.Output}, {"Cache writes", sum.Cost.CacheWrite}, {"Cache reads", sum.Cost.CacheRead}} {
		fmt.Fprintf(b, `<div><dt>%s</dt><dd>%s</dd></div>`, part.name, formatUSD(part.usd))
	}
	b.WriteString(`</dl>`)
	if len(sum.Models) > 0 {
		b.WriteString(`<div class="chips">`)
		for _, m := range sum.Models {
			if m.Priced {
				fmt.Fprintf(b, `<span class="chip">%s %s</span>`, html.EscapeString(m.Name), formatUSD(m.Cost.total()))
			} else {
				fmt.Fprintf(b, `<span class="chip" title="No API price known for this model">%s · %s tokens, no price</span>`, html.EscapeString(m.Name), formatTokens(m.Tokens.tokens()))
			}
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	renderCache(b, sum, period)

	if !sum.Since.IsZero() {
		fmt.Fprintf(b, `<p class="cost-note">Counting started %s, so this covers less than the %s.</p>`, dateTag(sum.Since), period)
	}
	if sum.Unpriced.Requests > 0 {
		fmt.Fprintf(b, `<p class="cost-note">%s tokens went to models without a known API price and are not in the total.</p>`, formatTokens(sum.Unpriced.tokens()))
	}
	if len(sum.Accounts) == 0 {
		fmt.Fprintf(b, `<p class="cost-note">No requests counted in the %s yet.</p>`, period)
		return
	}
	// The per-account breakdown is detail most visits skip; the script remembers whether the
	// viewer keeps it open.
	fmt.Fprintf(b, `<details class="more cost-more"><summary class="btn ghost"><span class="more-closed">Show per account (%d)</span><span class="more-open">Hide per account</span>`+chevronIcon+`</summary>`, len(sum.Accounts))
	b.WriteString(`<ul class="cost-cards">`)
	for _, ac := range sum.Accounts {
		fmt.Fprintf(b, `<li class="cost-card"><span class="name">%s</span><span class="amount">%s</span><span class="meta">%s · %s tokens</span><ul>`,
			breakableLabel(ac.Account), formatUSD(ac.Cost.total()), plural(ac.Tokens.Requests, "request"), formatTokens(ac.Tokens.tokens()))
		if c := ac.Cache; c.Read+c.Write > 0 {
			word := "saved"
			if c.saved() < 0 {
				word = "extra"
			}
			fmt.Fprintf(b, `<li><span>%s cache hits · %s %s</span></li>`, formatShare(c.hitRate()), formatUSD(math.Abs(c.saved())), word)
		}
		for _, m := range ac.Models {
			value := formatUSD(m.Cost.total())
			if !m.Priced {
				value = formatTokens(m.Tokens.tokens()) + " tokens"
			}
			fmt.Fprintf(b, `<li><span>%s</span><span>%s</span></li>`, html.EscapeString(m.Name), value)
		}
		b.WriteString(`</ul></li>`)
	}
	b.WriteString(`</ul></details>`)
}

// formatUSD writes dollars with cents and thousands separators: "$1,234.56".
func formatUSD(v float64) string {
	switch {
	case v <= 0:
		return "$0.00"
	case v < 0.01:
		return "&lt;$0.01"
	}
	cents := int64(math.Round(v * 100))
	return "$" + groupThousands(cents/100) + fmt.Sprintf(".%02d", cents%100)
}

// formatTokens shortens a token count: 950, 12.3K, 4.5M, 1.2B.
func formatTokens(n int64) string {
	f := float64(n)
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case f < 999_950:
		return trimZero(f/1e3) + "K"
	case f < 999_950_000:
		return trimZero(f/1e6) + "M"
	default:
		return trimZero(f/1e9) + "B"
	}
}

func trimZero(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}

func groupThousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func plural(n int64, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return groupThousands(n) + " " + word + "s"
}
