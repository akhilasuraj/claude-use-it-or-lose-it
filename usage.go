package main

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// Every Claude response carries Anthropic's rate-limit headers, so each request served by an
// account also tells us that account's current usage, for free. These updates keep the order
// current between the timed usage checks.
var headerWindows = []struct {
	window string // usage API window key
	prefix string // Anthropic-Ratelimit-Unified-<prefix>-Utilization / -Reset
}{
	{fiveHourWindow, "5h"},
	{allModelsWindow, "7d"},
}

// hostUsageRecord is a usage record with a field newer than the SDK this plugin is built with.
// The outer Detail takes the place of the embedded one when decoding.
type hostUsageRecord struct {
	pluginapi.UsageRecord
	Detail hostUsageDetail
}

type hostUsageDetail struct {
	pluginapi.UsageDetail
	// CacheCreation1hTokens is the part of CacheCreationTokens written to the 1-hour cache.
	// Proxies from before v8.1 do not send it.
	CacheCreation1hTokens int64
}

// handleUsage receives one usage record from the host. It must stay cheap: the host delivers
// records from a queue and waits for each call.
func handleUsage(raw []byte) {
	var rec hostUsageRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		hostLog("warn", pluginName+": skipping an unreadable usage record", map[string]any{"error": err.Error()})
		return
	}
	if !isClaude(rec.Provider) || rec.AuthID == "" {
		return
	}
	at := rec.RequestedAt
	if at.IsZero() {
		at = time.Now()
	}
	// The rate-limit headers come with the start of the response, which can be many minutes
	// before its end. Readings carry that time, so they never replace newer ones.
	headersAt := at.Add(max(rec.TTFT, 0))
	if rec.Latency > 0 {
		at = at.Add(rec.Latency)
	}
	if rec.Failed {
		// Not counted as sent, and it proves nothing about the login. A rate limit makes the
		// proxy hold the account back, so show that now rather than at the next check, and
		// keep its headers: they tell whether a limit was full.
		if rec.Failure.StatusCode == http.StatusTooManyRequests {
			windows := windowsFromHeaders(rec.ResponseHeaders, at)
			markRateLimited(rec.AuthID, windows, at)
			logUnexplainedRefusal(rec, windows)
		}
		return
	}
	stats.recordServed(rec.AuthID)
	recordCost(rec, at)
	windows := windowsFromHeaders(rec.ResponseHeaders, headersAt)
	if len(windows) == 0 {
		return
	}
	applyHeaderWindows(rec.AuthID, windows, headersAt)
}

// logUnexplainedRefusal logs a rate limit that neither the weekly nor the 5-hour limit explains.
// The page can only show such an account as Paused, so the log says which limit Anthropic named.
func logUnexplainedRefusal(rec hostUsageRecord, windows map[string]usageWindow) {
	for _, w := range windows {
		if w.Utilization >= 100 {
			return
		}
	}
	fields := map[string]any{"account": accountKey(rec.AuthID), "model": rec.Model,
		"limit":  firstNonEmpty(headerValue(rec.ResponseHeaders, "Anthropic-Ratelimit-Unified-Representative-Claim"), "not named"),
		"status": firstNonEmpty(headerValue(rec.ResponseHeaders, "Anthropic-Ratelimit-Unified-Status"), "not given")}
	for key, w := range windows {
		fields[key] = w.Utilization
	}
	hostLog("warn", pluginName+": refused with a rate limit while the weekly and 5-hour limits show room", fields)
}

// windowsFromHeaders reads the unified 5-hour and 7-day windows from Anthropic response
// headers. Utilization is sent as a fraction (0.42) and reset times as Unix seconds.
func windowsFromHeaders(h http.Header, at time.Time) map[string]usageWindow {
	out := map[string]usageWindow{}
	for _, hw := range headerWindows {
		rawUtil := headerValue(h, "Anthropic-Ratelimit-Unified-"+hw.prefix+"-Utilization")
		rawReset := headerValue(h, "Anthropic-Ratelimit-Unified-"+hw.prefix+"-Reset")
		rejected := strings.EqualFold(strings.TrimSpace(headerValue(h, "Anthropic-Ratelimit-Unified-"+hw.prefix+"-Status")), "rejected")
		util, errUtil := strconv.ParseFloat(rawUtil, 64)
		if errUtil != nil || math.IsNaN(util) || math.IsInf(util, 0) || util < 0 {
			if !rejected {
				continue
			}
			util = 1
		}
		w := usageWindow{Utilization: math.Round(util*1000) / 10, At: at}
		if rejected {
			// Anthropic refused the request on this limit, so it is full whatever the figure says.
			w.Utilization = math.Max(w.Utilization, 100)
		}
		if reset, ok := parseResetHeader(rawReset); ok {
			w.ResetsAt = reset
		}
		out[hw.window] = w
	}
	return out
}

func headerValue(h http.Header, name string) string {
	for key, values := range h {
		if strings.EqualFold(key, name) && len(values) > 0 {
			return strings.TrimSpace(values[0])
		}
	}
	return ""
}

func parseResetHeader(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	if secs, err := strconv.ParseInt(raw, 10, 64); err == nil && secs > 0 {
		return time.Unix(secs, 0).UTC(), true
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// applyHeaderWindows merges header-derived windows into the cached account and records a
// history sample. Accounts the timed check has not listed yet are ignored.
func applyHeaderWindows(authID string, windows map[string]usageWindow, at time.Time) {
	served := time.Now()
	acc, ok := state.updateAccount(authID, func(acc *accountState) {
		acc.Windows = mergeWindows(acc.Windows, windows)
		// A served request proves the credential works, so a stale check error no longer applies.
		acc.clearProblem()
		acc.ServedAt = served
	})
	if ok {
		history.add(acc, at)
	}
}

// markRateLimited records a request Anthropic refused with a rate limit: the proxy now holds
// the account back, and the response headers still carry its usage. Unlike a served request
// it does not clear a failed check. The proxy may hold the account back for that model only;
// the next pick for another model offers it again, and markOffered then clears the mark.
func markRateLimited(authID string, windows map[string]usageWindow, at time.Time) {
	acc, ok := state.updateAccount(authID, func(acc *accountState) {
		acc.Windows = mergeWindows(acc.Windows, windows)
		// Records come through a queue, so a refusal can arrive after the cooldown it caused
		// has ended and a pick has offered the account again. Order by when it happened.
		if at.After(acc.AvailabilityAt) {
			acc.Unavailable, acc.RetryAfter, acc.AvailabilityAt = true, time.Time{}, at
		}
	})
	if ok && len(windows) > 0 {
		history.add(acc, at)
	}
}

// isClaude reports whether a provider or type name from the host means Claude.
func isClaude(name string) bool {
	return strings.EqualFold(strings.TrimSpace(name), claudeProvider)
}

// limitWindows are the limits that decide whether an account can take requests.
var limitWindows = []string{allModelsWindow, fiveHourWindow}

// mergeChecked combines the readings of a usage check (checked) with what was known before
// (prev). The check is the authority: a window it no longer reports is dropped, and its reset
// time is taken as given, even when empty. Only a reading taken by a served request after
// since (the start of the check) wins over it. One exception: a limit already seen full stays
// full for the rest of its cycle (see stillFull). It never mutates its inputs.
func mergeChecked(prev, checked map[string]usageWindow, since time.Time) map[string]usageWindow {
	out := make(map[string]usageWindow, len(checked))
	for k, v := range checked {
		if p, ok := prev[k]; ok && stillFull(p, v, since) {
			v.Utilization = p.Utilization
		}
		out[k] = v
	}
	for k, v := range prev {
		if v.At.Before(since) {
			continue
		}
		if c, ok := out[k]; ok {
			if !v.At.After(c.At) {
				continue
			}
			if stillFull(c, v, since) {
				v.Utilization = c.Utilization
			}
		}
		out[k] = v
	}
	return out
}

// fullMargin is how far below 100 percent a usage check may read and still be taken as
// lagging behind a limit already seen full, rather than as a reset.
// sub2api uses the same margin to keep samples hugging 100 from flapping.
const fullMargin = 5

// stillFull reports whether another reading (checked) understates a limit an earlier reading
// (prev) showed full in the same cycle. Usage within a cycle only grows, but the usage check
// can lag or round down: a request refused at 100 percent is followed by a check saying 99.
// Taking that 99 would show a full account as having room and lift the cooldown the refusal
// caused, so the account is offered, refused and paused again until the limit resets. Only
// a check within fullMargin of full is overruled: an early reset drops the usage well below
// that, or starts a new cycle with a new reset time, so it still comes through.
func stillFull(prev, checked usageWindow, now time.Time) bool {
	if prev.Utilization < 100 || checked.Utilization >= prev.Utilization || checked.Utilization < 100-fullMargin {
		return false
	}
	if prev.ResetsAt.IsZero() || checked.ResetsAt.IsZero() || !prev.ResetsAt.After(now) {
		return false
	}
	return math.Abs(prev.ResetsAt.Sub(checked.ResetsAt).Seconds()) < cycleMatch.Seconds()
}

// mergeWindows returns a new map holding, for each window, whichever reading is newer. As in
// mergeChecked, a limit seen full stays full (see stillFull): when Anthropic refuses a request,
// others sent just before it are still being answered, and they report 99 percent. Their records
// can arrive before or after the refusal's.
// It never mutates its inputs, because snapshots share the window maps.
func mergeWindows(old, fresh map[string]usageWindow) map[string]usageWindow {
	out := make(map[string]usageWindow, len(old)+len(fresh))
	for k, v := range old {
		out[k] = v
	}
	for k, v := range fresh {
		if prev, ok := out[k]; ok && prev.At.After(v.At) {
			if stillFull(v, prev, v.At) {
				prev.Utilization = v.Utilization
				out[k] = prev
			}
			continue
		}
		if v.ResetsAt.IsZero() {
			// Some responses omit the reset time; keep the one we already know, if it had not
			// passed yet when this reading was taken (a passed one belongs to an older cycle).
			if prev, ok := out[k]; ok && prev.ResetsAt.After(v.At) {
				v.ResetsAt = prev.ResetsAt
			}
		}
		if prev, ok := out[k]; ok && stillFull(prev, v, v.At) {
			v.Utilization = prev.Utilization
		}
		out[k] = v
	}
	return out
}
