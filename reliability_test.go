package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// Unsaved tallies and readings must reach the disk without waiting for a usage check: the
// proxy is often stopped by force, which skips the save at shutdown.
func TestUnsavedDataIsWrittenBetweenChecks(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	dir := t.TempDir()
	history.load(filepath.Join(dir, historyFile))
	costs.load(filepath.Join(dir, costFile))
	now := time.Now()
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Label: "a@example.com", Windows: roomWindows(now)}
	state.mu.Unlock()
	handleUsage(usageRecord("a", "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6}))
	history.add(snapshotAccounts()["a"], now)

	r := &refresher{stop: make(chan struct{})}
	done := make(chan struct{})
	go func() { r.saveLoop(5 * time.Millisecond); close(done) }()
	saved := &costStore{accounts: map[string]map[costKey]*tokenTally{}}
	deadline := time.Now().Add(3 * time.Second)
	for {
		saved.load(filepath.Join(dir, costFile))
		if saved.summarize(now, time.Hour).Tokens.Requests > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the tallies were not saved")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(r.stop)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the save loop did not stop")
	}
	h := &historyStore{accounts: map[string][]sample{}}
	h.load(filepath.Join(dir, historyFile))
	if len(h.accounts["a@example.com"]) == 0 {
		t.Fatal("the usage history was not saved")
	}
}

// The proxy announces an update to the running copy before it loads the new one. That is the
// old copy's last chance to write, since the new one then owns the files.
func TestQuiesceSavesUnsavedData(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	path := filepath.Join(t.TempDir(), costFile)
	costs.load(path)
	now := time.Now()
	handleUsage(usageRecord("a", "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6}))
	raw, err := handleMethod(pluginabi.MethodPluginQuiesce, nil)
	if err != nil || !strings.Contains(string(raw), `"ok":true`) {
		t.Fatalf("quiesce = %s, %v", raw, err)
	}
	next := &costStore{accounts: map[string]map[costKey]*tokenTally{}}
	next.load(path)
	if got := next.summarize(now, time.Hour).Tokens.Requests; got != 1 {
		t.Fatalf("the new copy finds %d requests, want 1", got)
	}
}

func TestPanicDoesNotReachTheProxy(t *testing.T) {
	boom := func(string, []byte) ([]byte, error) { panic("boom") }
	raw, err := guardCall(boom, pluginabi.MethodSchedulerPick, nil)
	var env envelope
	if err != nil || json.Unmarshal(raw, &env) != nil || !env.OK {
		t.Fatalf("pick = %s, %v; want an answer", raw, err)
	}
	var res pluginapi.SchedulerPickResponse
	if json.Unmarshal(env.Result, &res) != nil || res.Handled {
		t.Fatalf("pick = %+v; want the normal routing", res)
	}
	if _, err := guardCall(boom, pluginabi.MethodManagementHandle, nil); err == nil {
		t.Fatal("other calls report the failure")
	}
	guard("test", func() { panic("boom") }) // must return
}

// After a restart the usage checks can fail for a while. The reset times already on disk must
// still order the accounts, or whichever account serves first keeps every request.
func TestKnownResetsSurviveARestart(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	past := now.Add(-time.Hour)
	weekly := func(in time.Duration, pct float64) map[string]usageWindow {
		return map[string]usageWindow{
			allModelsWindow: {Utilization: pct, ResetsAt: now.Add(in), At: past},
			fiveHourWindow:  {Utilization: 70, ResetsAt: now.Add(-time.Minute), At: past},
		}
	}
	a, b := entry("a"), entry("b")
	a.Label, b.Label = "a@example.com", "b@example.com"
	history.add(accountState{ID: "a", Label: a.Label, Windows: weekly(150*time.Hour, 10)}, past)
	history.add(accountState{ID: "b", Label: b.Label, Windows: weekly(10*time.Hour, 40)}, past)
	fail := errors.New("offline")
	refreshWith(t, &fakeHost{entries: []pluginapi.HostAuthFileEntry{a, b}, fetchErr: map[string]error{a.AuthIndex: fail, b.AuthIndex: fail}})
	got := snapshotAccounts()
	if id := choose([]pluginapi.SchedulerAuthCandidate{cand("a", 0), cand("b", 0)}, got, pluginConfig{}, now); id != "b" {
		t.Fatalf("picked %q; b resets first", id)
	}
	w := got["b"].Windows[allModelsWindow]
	if w.Utilization != 40 || w.At.Unix() != past.Unix() {
		t.Fatalf("restored reading = %+v; it must keep its own time", w)
	}
	if _, ok := got["b"].Windows[fiveHourWindow]; ok {
		t.Fatal("a limit that has reset since must not be restored")
	}
}

func rateHeaders(pct float64, reset time.Time) http.Header {
	h := http.Header{}
	for _, p := range []string{"5h", "7d"} {
		h.Set("Anthropic-Ratelimit-Unified-"+p+"-Utilization", strconv.FormatFloat(pct/100, 'f', -1, 64))
		h.Set("Anthropic-Ratelimit-Unified-"+p+"-Reset", strconv.FormatInt(reset.Unix(), 10))
	}
	return h
}

// The headers arrive when a response starts, so a long response that ends late must not
// overwrite what was learned while it was running.
func TestLongResponseDoesNotOverwriteNewerReadings(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	reset := now.Add(3 * time.Hour)
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Windows: map[string]usageWindow{
		allModelsWindow: {Utilization: 100, ResetsAt: reset, At: now.Add(-5 * time.Minute)}}}
	state.mu.Unlock()
	rec := pluginapi.UsageRecord{Provider: "claude", AuthID: "a", RequestedAt: now.Add(-15 * time.Minute),
		Latency: 15 * time.Minute, TTFT: 2 * time.Second, ResponseHeaders: rateHeaders(90, reset)}
	raw, _ := json.Marshal(rec)
	handleUsage(raw)
	if got := snapshotAccounts()["a"].Windows[allModelsWindow].Utilization; got != 100 {
		t.Fatalf("weekly usage = %v; the reading from 15 minutes ago replaced the newer one", got)
	}
	// A response that started after the last reading still updates it.
	rec.RequestedAt, rec.Latency = now.Add(-time.Minute), 30*time.Second
	rec.ResponseHeaders = rateHeaders(12, reset.Add(weekLength))
	raw, _ = json.Marshal(rec)
	handleUsage(raw)
	if got := snapshotAccounts()["a"].Windows[allModelsWindow].Utilization; got != 12 {
		t.Fatalf("weekly usage = %v; want the newer reading", got)
	}
}

func TestParseUsageRejectsAnAnswerItDoesNotKnow(t *testing.T) {
	for _, body := range []string{`{}`, `{"limits":[]}`, `{"five_hour":null,"seven_day":{"used":40}}`,
		`{"seven_day":{"used":40,"resets_at":"2026-11-27T09:00:00+00:00"}}`,
		`{"seven_day":{"utilization":40,"resets_at":"soon"}}`} {
		if w, err := parseUsage([]byte(body)); err == nil {
			t.Errorf("%s = %v; want an error, so the last readings are kept", body, w)
		}
	}
	for _, body := range []string{
		`{"five_hour":null,"seven_day":null}`,
		`{"five_hour":null,"seven_day":{"utilization":40,"resets_at":null}}`,
		`{"five_hour":{"utilization":null,"resets_at":null},"seven_day":{"utilization":40,"resets_at":null}}`,
		`{"seven_day":{"utilization":40,"resets_at":"2026-11-27T09:00:00+00:00"}}`,
	} {
		if _, err := parseUsage([]byte(body)); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestChangingTheHistoryFolderBackDoesNotDoubleCount(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	a, b := filepath.Join(t.TempDir(), costFile), filepath.Join(t.TempDir(), costFile)
	count := func() int64 { return costs.summarize(now, time.Hour).Tokens.Requests }
	send := func() {
		handleUsage(usageRecord("x", "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6}))
	}
	costs.load(a)
	send()
	costs.save()
	for i, path := range []string{b, a, b} {
		costs.load(path)
		costs.save()
		if got := count(); got != 1 {
			t.Fatalf("switch %d: %d requests, want 1", i+1, got)
		}
	}
	send()
	costs.load(a)
	if got := count(); got != 2 {
		t.Fatalf("%d requests after another one, want 2", got)
	}
}

// Tallies counted while the file was unreadable at startup are not in it, so they are added.
func TestTalliesCountedBeforeTheFirstReadAreAdded(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	path := filepath.Join(t.TempDir(), costFile)
	send := func() {
		handleUsage(usageRecord("x", "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6}))
	}
	costs.load(path)
	send()
	costs.save()
	costs.mu.Lock()
	costs.accounts, costs.loaded, costs.pending = map[string]map[costKey]*tokenTally{}, true, true
	costs.mu.Unlock()
	send()
	costs.save()
	if got := costs.summarize(now, time.Hour).Tokens.Requests; got != 2 {
		t.Fatalf("%d requests, want 2", got)
	}
}

func TestOneHourCacheWritesPayTheirOwnRate(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	path := filepath.Join(t.TempDir(), costFile)
	costs.load(path)
	now := time.Now()
	send := func(detail string) {
		handleUsage([]byte(`{"Provider":"claude","AuthID":"a","Model":"claude-opus-5-6","RequestedAt":"` + now.Format(time.RFC3339Nano) + `","Detail":` + detail + `}`))
	}
	send(`{"CacheCreationTokens":1000000,"CacheCreation5mTokens":400000,"CacheCreation1hTokens":600000}`)
	want := 0.4*5 + 0.6*8.0
	if got := costs.summarize(now, time.Hour).Cost.CacheWrite; !near(got, want) {
		t.Fatalf("cache writes = %v, want %v", got, want)
	}
	// Older proxies do not report the split; those writes keep the 5-minute rate.
	send(`{"CacheCreationTokens":1000000}`)
	send(`{"CacheCreationTokens":1000000,"CacheCreation1hTokens":null}`)
	costs.save()
	again := &costStore{accounts: map[string]map[costKey]*tokenTally{}}
	again.load(path)
	if got := again.summarize(now, time.Hour).Cost.CacheWrite; !near(got, want+10) {
		t.Fatalf("after a reload cache writes = %v, want %v", got, want+10)
	}
}

// The usage check and the response headers report the same reset a second apart. Ordering by
// the exact second would swap two such accounts on every reading, and each swap loses the
// prompt cache.
func TestResetsASecondApartDoNotSwapAccounts(t *testing.T) {
	now := time.Now()
	at := now.Add(24 * time.Hour).Truncate(time.Hour)
	accounts := func(a, b time.Time) map[string]accountState {
		return map[string]accountState{
			"a": {ID: "a", Windows: map[string]usageWindow{allModelsWindow: {ResetsAt: a}}},
			"b": {ID: "b", Windows: map[string]usageWindow{allModelsWindow: {ResetsAt: b}}},
		}
	}
	cands := []pluginapi.SchedulerAuthCandidate{cand("a", 0), cand("b", 0)}
	for _, acc := range []map[string]accountState{accounts(at, at.Add(-time.Second)), accounts(at.Add(-time.Second), at)} {
		if id := choose(cands, acc, pluginConfig{}, now); id != "a" {
			t.Fatalf("picked %q; the same reset must keep the same account", id)
		}
	}
	if id := choose(cands, accounts(at, at.Add(-5*time.Minute)), pluginConfig{}, now); id != "b" {
		t.Fatalf("picked %q; a really sooner reset still wins", id)
	}
}

func TestPageKeepsItsPlaceAndShowsFailedUpdates(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Label: "a@example.com", Windows: roomWindows(now)}
	state.accounts["b"] = accountState{ID: "b", Label: "b@example.com", LoginExpired: true}
	state.mu.Unlock()
	handleUsage(usageRecord("a", "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 1e6}))
	page := string(renderPage("", now))
	// The script puts focus back by id after an update, without scrolling to it.
	for _, want := range []string{`preventScroll:true`, `id="more-7d"`, `id="more-30d"`, `id="order"`, `id="chart-`, `id="login-`,
		`visibilitychange`, `AbortSignal.timeout(`, `offline`} {
		if !strings.Contains(page, want) {
			t.Errorf("page lacks %q", want)
		}
	}
}
