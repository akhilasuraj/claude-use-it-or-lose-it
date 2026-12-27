package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// These replay what happened at a weekly limit: Anthropic refuses one request while others,
// sent just before, are still being answered and report 99 percent. The refusal has to win in
// whatever order the records arrive, or the page shows a paused account with room left.

func limitRecord(at time.Time, weekly string, refused bool, reset time.Time) []byte {
	h := http.Header{}
	h.Set("Anthropic-Ratelimit-Unified-5h-Utilization", "0.01")
	h.Set("Anthropic-Ratelimit-Unified-5h-Reset", reset.Add(-20*time.Hour).Format(time.RFC3339))
	h.Set("Anthropic-Ratelimit-Unified-7d-Utilization", weekly)
	h.Set("Anthropic-Ratelimit-Unified-7d-Reset", reset.Format(time.RFC3339))
	rec := pluginapi.UsageRecord{Provider: "claude", AuthID: "b", Model: "claude-opus-5-6", RequestedAt: at, TTFT: time.Second, Latency: time.Second, ResponseHeaders: h}
	if refused {
		h.Set("Anthropic-Ratelimit-Unified-7d-Status", "rejected")
		rec.Failed, rec.Failure.StatusCode = true, http.StatusTooManyRequests
	}
	raw, _ := json.Marshal(rec)
	return raw
}

func TestRefusalAtTheWeeklyLimitSurvivesLateResponses(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	reset := now.Add(22 * time.Hour)
	refusal := limitRecord(now.Add(-10*time.Second), "1.0", true, reset)
	late := limitRecord(now.Add(-8*time.Second), "0.99", false, reset)
	for name, records := range map[string][][]byte{
		"refusal first":       {refusal, late},
		"late response first": {late, refusal},
	} {
		resetGlobals(t)
		t.Cleanup(func() { resetGlobals(t) })
		state.mu.Lock()
		state.accounts["b"] = accountState{ID: "b", Label: "b@example.com", Windows: map[string]usageWindow{
			allModelsWindow: {Utilization: 99, ResetsAt: reset, At: now.Add(-time.Minute)}}}
		state.mu.Unlock()
		for _, r := range records {
			handleUsage(r)
		}
		acc := snapshotAccounts()["b"]
		if got := acc.Windows[allModelsWindow].Utilization; got != 100 || !acc.exhausted(now) {
			t.Errorf("%s: weekly usage = %v; want 100", name, got)
		}
		var b bytes.Buffer
		renderApp(&b, "", now)
		if s := b.String(); !strings.Contains(s, "Limit reached") {
			t.Errorf("%s: the page does not say the limit is reached", name)
		}
	}
}

func TestLateResponseDuringACheckKeepsTheLimitFull(t *testing.T) {
	now := time.Now()
	reset := now.Add(22 * time.Hour)
	prev := map[string]usageWindow{allModelsWindow: {Utilization: 99, ResetsAt: reset, At: now.Add(2 * time.Second)}}
	checked := map[string]usageWindow{allModelsWindow: {Utilization: 100, ResetsAt: reset.Add(-time.Second), At: now.Add(time.Second)}}
	if got := mergeChecked(prev, checked, now)[allModelsWindow].Utilization; got != 100 {
		t.Errorf("weekly usage = %v; want 100", got)
	}
}

func TestResponsesStillShowAnEarlyReset(t *testing.T) {
	now := time.Now()
	reset := now.Add(22 * time.Hour)
	full := map[string]usageWindow{allModelsWindow: {Utilization: 100, ResetsAt: reset, At: now}}
	for name, fresh := range map[string]usageWindow{
		"same reset time": {Utilization: 2, ResetsAt: reset, At: now.Add(time.Minute)},
		"new cycle":       {Utilization: 97, ResetsAt: reset.Add(weekLength), At: now.Add(time.Minute)},
	} {
		if got := mergeWindows(full, map[string]usageWindow{allModelsWindow: fresh})[allModelsWindow].Utilization; got != fresh.Utilization {
			t.Errorf("%s: weekly usage = %v; want %v", name, got, fresh.Utilization)
		}
	}
}
