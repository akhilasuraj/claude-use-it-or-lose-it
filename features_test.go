package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestWindowsFromHeaders(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	h := http.Header{}
	h.Set("Anthropic-Ratelimit-Unified-5h-Utilization", "0.42")
	h.Set("Anthropic-Ratelimit-Unified-5h-Reset", "1795600800")
	h.Set("anthropic-ratelimit-unified-7d-utilization", "0.873")
	h.Set("Anthropic-Ratelimit-Unified-7d-Reset", "1795900000")
	got := windowsFromHeaders(h, at)
	if w := got["five_hour"]; w.Utilization != 42 || w.ResetsAt.Unix() != 1795600800 || !w.At.Equal(at) {
		t.Fatalf("five_hour = %+v", w)
	}
	if w := got["seven_day"]; math.Abs(w.Utilization-87.3) > 1e-9 || w.ResetsAt.Unix() != 1795900000 {
		t.Fatalf("seven_day = %+v", w)
	}
	if len(windowsFromHeaders(http.Header{"Content-Type": {"x"}}, at)) != 0 {
		t.Fatal("headers without rate limits must give no windows")
	}
}

func TestMergeWindowsKeepsNewerAndReset(t *testing.T) {
	t0 := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	reset := t0.Add(48 * time.Hour)
	old := map[string]usageWindow{
		"seven_day":      {Utilization: 50, ResetsAt: reset, At: t0},
		"seven_day_opus": {Utilization: 5, ResetsAt: reset, At: t0},
	}
	fresh := map[string]usageWindow{"seven_day": {Utilization: 55, At: t0.Add(time.Minute)}}
	got := mergeWindows(old, fresh)
	if got["seven_day"].Utilization != 55 || !got["seven_day"].ResetsAt.Equal(reset) {
		t.Fatalf("seven_day = %+v; want newer reading with known reset", got["seven_day"])
	}
	if got["seven_day_opus"].Utilization != 5 {
		t.Fatal("windows the headers lack must be kept")
	}
	stale := map[string]usageWindow{"seven_day": {Utilization: 1, At: t0.Add(-time.Hour)}}
	if mergeWindows(got, stale)["seven_day"].Utilization != 55 {
		t.Fatal("an older reading must not replace a newer one")
	}
	if old["seven_day"].Utilization != 50 {
		t.Fatal("mergeWindows mutated its input")
	}
}

func resetGlobals(t *testing.T) {
	t.Helper()
	claimPath.Store("")
	standingDown.Store(false)
	state.mu.Lock()
	state.accounts = map[string]accountState{}
	state.lastRun, state.nextRun, state.lastErr = time.Time{}, time.Time{}, ""
	state.running, state.cleared = false, map[string]time.Time{}
	state.checkedAll.Store(true)
	state.host = liveHost{}
	state.mu.Unlock()
	stats.mu.Lock()
	stats.counts, stats.served = map[string]int64{}, map[string]int64{}
	stats.lastID, stats.lastAt = "", time.Time{}
	stats.mu.Unlock()
	history.mu.Lock()
	history.accounts, history.path, history.dirty = map[string][]sample{}, "", false
	history.isLoaded, history.pendingLoad = false, false
	history.mu.Unlock()
	costs.mu.Lock()
	costs.accounts, costs.path, costs.dirty, costs.since = map[string]map[costKey]*tokenTally{}, "", false, time.Time{}
	costs.loaded, costs.pending = false, false
	costs.mu.Unlock()
	currentConfig.Store(pluginConfig{})
}

func TestHandleUsageUpdatesAccountFromHeaders(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Label: "a@example.com", Error: "usage endpoint returned HTTP 429",
		Windows: map[string]usageWindow{"seven_day": {Utilization: 10, ResetsAt: now.Add(time.Hour), At: now.Add(-time.Hour)}}}
	state.mu.Unlock()

	h := http.Header{}
	h.Set("Anthropic-Ratelimit-Unified-7d-Utilization", "0.25")
	raw, _ := json.Marshal(pluginapi.UsageRecord{Provider: "claude", AuthID: "a", RequestedAt: now, ResponseHeaders: h})
	handleUsage(raw)

	acc := snapshotAccounts()["a"]
	if acc.Windows["seven_day"].Utilization != 25 || acc.Error != "" || acc.ServedAt.IsZero() {
		t.Fatalf("account after header update = %+v", acc)
	}
	if n := servedCount("a"); n != 1 {
		t.Fatalf("served = %d; want 1", n)
	}
	// Other providers are ignored.
	raw, _ = json.Marshal(pluginapi.UsageRecord{Provider: "codex", AuthID: "a", ResponseHeaders: h})
	handleUsage(raw)
	if servedCount("a") != 1 {
		t.Fatal("non-Claude usage was counted")
	}
}

func TestShadowModeCountsButDoesNotRoute(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Windows: map[string]usageWindow{"seven_day": {ResetsAt: now.Add(time.Hour)}}}
	state.mu.Unlock()
	currentConfig.Store(pluginConfig{Shadow: true})

	req, _ := json.Marshal(pluginapi.SchedulerPickRequest{Candidates: []pluginapi.SchedulerAuthCandidate{cand("a", 0)}})
	raw, err := pick(req)
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Result pluginapi.SchedulerPickResponse `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	if env.Result.Handled || env.Result.AuthID != "" {
		t.Fatalf("shadow pick = %+v; want unhandled", env.Result)
	}
	if stats.counts["a"] != 1 {
		t.Fatalf("would-pick count = %d; want 1", stats.counts["a"])
	}
}

func TestParseConfigShadowAndHistoryDir(t *testing.T) {
	cfg, err := parseConfig([]byte("\"Watch only, do not change routing\": true\n\"Folder for usage history\": /data/uiol\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Shadow || cfg.historyPath() != filepath.Join("/data/uiol", historyFile) {
		t.Fatalf("parsed %+v, path %s", cfg, cfg.historyPath())
	}
}

func TestPaceProjection(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	cur := usageWindow{Utilization: 40, ResetsAt: now.Add(60 * time.Hour)}
	// 30 -> 40 over 10 hours: 1 point per hour, 60 hours left -> would reach 100.
	fast := paceFor([]point{{At: now.Add(-10 * time.Hour), Pct: 30}, {At: now, Pct: 40}}, cur, now)
	if !fast.Known || math.Abs(fast.PerHour-1) > 1e-9 || fast.Projected != 100 || fast.Unused != 0 || fast.RunsOutAt.IsZero() {
		t.Fatalf("fast pace = %+v", fast)
	}
	// 38 -> 40 over 10 hours: 0.2 per hour -> 52 at reset, 48 unused.
	slow := paceFor([]point{{At: now.Add(-10 * time.Hour), Pct: 38}}, cur, now)
	if math.Abs(slow.Projected-52) > 1e-9 || math.Abs(slow.Unused-48) > 1e-9 || !slow.RunsOutAt.IsZero() {
		t.Fatalf("slow pace = %+v", slow)
	}
	if math.Abs(slow.NeededPerHour-1) > 1e-9 {
		t.Fatalf("needed pace = %v; want 1", slow.NeededPerHour)
	}
	if paceFor([]point{{At: now.Add(-time.Hour), Pct: 39}}, cur, now).Known {
		t.Fatal("an hour of data must not give a rate")
	}
}

func TestHistoryBucketsAndPersistence(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	path := filepath.Join(t.TempDir(), "sub", historyFile)
	history.load(path)
	// Recent readings, so loading the file back does not prune them as too old.
	base := time.Now().Add(-time.Hour).Truncate(historyBucket)
	reset := base.Add(50 * time.Hour)
	acc := func(pct float64) accountState {
		return accountState{Label: "Me@Example.com", Windows: map[string]usageWindow{"seven_day": {Utilization: pct, ResetsAt: reset}}}
	}
	history.add(acc(10), base)
	history.add(acc(11), base.Add(3*time.Minute))  // same bucket: replaces
	history.add(acc(15), base.Add(12*time.Minute)) // next bucket: appends
	if got := history.accounts["me@example.com"]; len(got) != 2 || got[0].U["seven_day"] != 11 {
		t.Fatalf("samples = %+v", got)
	}
	history.save()

	history.mu.Lock()
	history.accounts = map[string][]sample{}
	history.mu.Unlock()
	history.load(path)
	points := history.cycle("me@example.com", "seven_day", reset)
	if len(points) != 2 || points[1].Pct != 15 {
		t.Fatalf("reloaded cycle = %+v", points)
	}
	if len(history.cycle("me@example.com", "seven_day", reset.Add(7*24*time.Hour))) != 0 {
		t.Fatal("readings from another cycle leaked in")
	}
}

func TestTokenStale(t *testing.T) {
	now := time.Date(2026, 11, 26, 21, 32, 9, 0, time.FixedZone("", 5*3600+1800))
	if !tokenStale("2026-11-26T21:32:00+05:30", now) {
		t.Fatal("an expired token is stale")
	}
	if !tokenStale("2026-11-26T21:32:30+05:30", now) {
		t.Fatal("a token expiring within the slack is stale")
	}
	if tokenStale("2026-11-27T05:32:16+05:30", now) {
		t.Fatal("a fresh token is not stale")
	}
	if tokenStale("", now) || tokenStale("garbage", now) {
		t.Fatal("an unknown expiry counts as fresh")
	}
}

func TestHeadersClearLoginExpired(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", Label: "a@example.com", Error: "usage endpoint returned HTTP 401", Problem: problemUnauthorized, FailCount: 2, LoginExpired: true}}
	state.mu.Unlock()
	applyHeaderWindows("a", map[string]usageWindow{"five_hour": {Utilization: 10}}, time.Now())
	got := snapshotAccounts()["a"]
	if got.LoginExpired || got.Error != "" || got.FailCount != 0 || got.Problem != problemNone {
		t.Fatalf("a served request should clear the expired flag, got %+v", got)
	}
}

func TestLoginExpiredAndRoom(t *testing.T) {
	if isLoginExpired(problemUnauthorized, 1, "active", "") {
		t.Fatal("a single HTTP 401 may be a token the proxy is about to renew")
	}
	if !isLoginExpired(problemUnauthorized, 2, "active", "") {
		t.Fatal("HTTP 401 on consecutive checks means the login expired")
	}
	if isLoginExpired(problemRenewing, 3, "active", "") {
		t.Fatal("a token waiting for renewal is not an expired login yet")
	}
	if !isLoginExpired(problemRenewing, renewingChecks, "active", "") {
		t.Fatal("a token that is never renewed means the login expired")
	}
	if !isLoginExpired(problemOther, 1, "error", "refresh token: invalid_grant") {
		t.Fatal("invalid_grant means the login expired")
	}
	if isLoginExpired(problemOther, 5, "active", "") {
		t.Fatal("a rate limit is not an expired login")
	}
	now := time.Now()
	full := accountState{Windows: map[string]usageWindow{"seven_day": {Utilization: 100, ResetsAt: now.Add(time.Hour)}, "five_hour": {}}}
	if hasRoom(full, now) {
		t.Fatal("a full account has no room")
	}
	reset := accountState{Windows: map[string]usageWindow{"seven_day": {Utilization: 3, ResetsAt: now.Add(7 * 24 * time.Hour)}, "five_hour": {}}}
	if !hasRoom(reset, now) {
		t.Fatal("a freshly reset account has room")
	}
}

func TestOnlyAllModelsAndFiveHourLimitsCount(t *testing.T) {
	now := time.Now()
	w := func(u float64, d time.Duration) usageWindow {
		return usageWindow{Utilization: u, ResetsAt: now.Add(d), At: now}
	}
	cands := []pluginapi.SchedulerAuthCandidate{
		{ID: "later", Provider: "claude"},
		{ID: "sooner", Provider: "claude"},
	}
	accounts := map[string]accountState{
		"later": {ID: "later", Windows: map[string]usageWindow{
			"seven_day": w(10, 96*time.Hour), "five_hour": w(0, time.Hour),
			// A model-specific reading resetting earlier must not change the order.
			"seven_day_opus": w(5, 2*time.Hour)}},
		"sooner": {ID: "sooner", Windows: map[string]usageWindow{
			"seven_day": w(50, 24*time.Hour), "five_hour": w(0, time.Hour),
			// A full model-specific reading must not make the account full.
			"seven_day_sonnet": w(100, 24*time.Hour)}},
	}
	// An old config.yaml that still has the removed setting parses, and the setting has no effect.
	cfg, err := parseConfig([]byte("\"Weekly limit to order by\": Opus\nweekly_window: seven_day_sonnet\n"))
	if err != nil {
		t.Fatal(err)
	}
	if id := choose(cands, accounts, cfg, now); id != "sooner" {
		t.Fatalf("the all-models weekly reset must decide, got %q", id)
	}
	if !hasRoom(accounts["sooner"], now) {
		t.Fatal("a full model-specific reading must not block clearing a cooldown")
	}
}

func servedCount(id string) int64 {
	stats.mu.Lock()
	defer stats.mu.Unlock()
	return stats.served[id]
}

func TestClassifyProblem(t *testing.T) {
	cases := []struct {
		err  error
		want checkProblem
	}{
		{nil, problemNone},
		{errNoAccessToken, problemNoToken},
		{errTokenRenewing, problemRenewing},
		{httpStatusError{code: 401}, problemUnauthorized},
		{fmt.Errorf("wrapped: %w", httpStatusError{code: 401}), problemUnauthorized},
		{httpStatusError{code: 500}, problemOther},
		{errors.New("decode credential: bad json"), problemOther},
	}
	for _, c := range cases {
		if got := classifyProblem(c.err); got != c.want {
			t.Errorf("classifyProblem(%v) = %d, want %d", c.err, got, c.want)
		}
	}
}

func TestFailureShownAndRetry(t *testing.T) {
	once := accountState{Problem: problemOther, FailCount: 1, FailStreak: 1}
	if once.failureShown() {
		t.Fatal("a single passing failure is not shown")
	}
	if !(accountState{Problem: problemOther, FailCount: 2}).failureShown() {
		t.Fatal("a repeated failure is shown")
	}
	if !(accountState{Problem: problemRenewing, FailCount: 1}).failureShown() {
		t.Fatal("a token being renewed is always shown")
	}
	if !once.retrySoon() {
		t.Fatal("a failed check is retried soon")
	}
	if !(accountState{Problem: problemOther, FailCount: retryChecks, FailStreak: retryChecks}).retrySoon() {
		t.Fatal("the last of the retryChecks retries is still soon")
	}
	if (accountState{Problem: problemOther, FailCount: retryChecks + 1, FailStreak: retryChecks + 1}).retrySoon() {
		t.Fatal("after retryChecks retries the normal interval applies")
	}
	if (accountState{Problem: problemUnauthorized, FailCount: 2, LoginExpired: true}).retrySoon() {
		t.Fatal("an expired login is not retried every two minutes")
	}
}

func TestParseBoolAndInt(t *testing.T) {
	for _, v := range []any{true, "yes", "On", "1", 1, "TRUE"} {
		if b, ok := parseBool(v); !b || !ok {
			t.Errorf("parseBool(%v) = %v, %v; want true", v, b, ok)
		}
	}
	for _, v := range []any{false, "no", "off", "0", 0, "False"} {
		if b, ok := parseBool(v); b || !ok {
			t.Errorf("parseBool(%v) = %v, %v; want false", v, b, ok)
		}
	}
	for _, v := range []any{"maybe", 2, 1.5, nil} {
		if _, ok := parseBool(v); ok {
			t.Errorf("parseBool(%v) accepted an unclear value", v)
		}
	}
	cfg, err := parseConfig([]byte("\"Move full accounts to the bottom\": \"off\"\n\"Watch only, do not change routing\": \"yes\"\n\"Check usage every (minutes)\": \" 12 \"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.deprioritizeExhausted() || !cfg.Shadow || cfg.interval() != 12*time.Minute {
		t.Fatalf("parsed %+v", cfg)
	}
	cfg, _ = parseConfig([]byte("\"Move full accounts to the bottom\": \"maybe\"\n"))
	if !cfg.deprioritizeExhausted() {
		t.Fatal("an unclear value keeps the default")
	}
}

func TestPaceNeedsReadingsThatSpanTwoHours(t *testing.T) {
	now := time.Now()
	cur := usageWindow{Utilization: 50, ResetsAt: now.Add(48 * time.Hour), At: now.Add(-3 * time.Hour)}
	// One old reading, which is also the current one: no span, so no pace.
	if p := paceFor([]point{{At: cur.At, Pct: 50}}, cur, now); p.Known {
		t.Fatalf("pace from a single reading: %+v", p)
	}
	// Readings that span one hour, ending three hours ago: still too short.
	short := []point{{At: now.Add(-4 * time.Hour), Pct: 40}, {At: cur.At, Pct: 50}}
	if p := paceFor(short, cur, now); p.Known {
		t.Fatalf("pace from one hour of readings: %+v", p)
	}
	// Two hours of readings: 10 points in 2 hours is 5 per hour, not diluted by the quiet hours since.
	cur.At = now.Add(-time.Hour)
	long := []point{{At: now.Add(-3 * time.Hour), Pct: 40}, {At: cur.At, Pct: 50}}
	if p := paceFor(long, cur, now); !p.Known || math.Abs(p.PerHour-5) > 1e-9 {
		t.Fatalf("pace = %+v; want 5 per hour", p)
	}
}

func TestPageMarksCoolingDownAccounts(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	w := func(d time.Duration) map[string]usageWindow {
		return map[string]usageWindow{"seven_day": {Utilization: 10, ResetsAt: now.Add(d)}, "five_hour": {Utilization: 0}}
	}
	state.mu.Lock()
	state.accounts = map[string]accountState{
		"cool": {ID: "cool", Label: "cool@example.com", Unavailable: true, Windows: w(time.Hour)},
		"used": {ID: "used", Label: "used@example.com", Windows: w(2 * time.Hour)},
		"next": {ID: "next", Label: "next@example.com", Windows: w(3 * time.Hour)},
	}
	state.mu.Unlock()
	page := string(renderPage("", now))
	hero := page[strings.Index(page, `id="inuse-title"`):]
	if !strings.HasPrefix(hero[strings.Index(hero, ">")+1:], "used@example.com") {
		t.Fatalf("the hero must show the account the proxy can use, got %.80s", hero)
	}
	for _, want := range []string{`>In use</span>`, `>Next</span>`} {
		if !strings.Contains(page, want) {
			t.Fatalf("page lacks %q", want)
		}
	}
	// The label must be on the cooling-down account's own row.
	table := page[strings.Index(page, "<tbody"):]
	row := table[strings.Index(table, "cool@example.com"):]
	row = row[:strings.Index(row, "</tr>")]
	if !strings.Contains(row, ">Paused<") {
		t.Fatal("the cooling-down account's row lacks its label")
	}
}

func TestPaceTextIsRelative(t *testing.T) {
	now := time.Now()
	p := pace{Known: true, PerHour: 10, RunsOutAt: now.Add(90 * time.Minute)}
	head, _ := paceSummary(p, now)
	if !strings.HasPrefix(head, "Runs out in ") {
		t.Fatalf("pace text %q is not relative", head)
	}
}

func TestLateServedRecordClearsProblem(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", Label: "a@example.com",
		Problem: problemUnauthorized, FailCount: 2, LoginExpired: true}}
	state.mu.Unlock()
	// A record whose reading is old still proves the login works.
	applyHeaderWindows("a", map[string]usageWindow{"seven_day": {Utilization: 5, At: now.Add(-time.Minute)}}, now.Add(-time.Minute))
	state.mu.RLock()
	acc := state.accounts["a"]
	state.mu.RUnlock()
	if acc.LoginExpired || acc.ServedAt.IsZero() {
		t.Fatalf("late record: %+v", acc)
	}
}

func TestMergeCheckedTrustsTheCheck(t *testing.T) {
	start := time.Now()
	prev := map[string]usageWindow{
		"five_hour":      {Utilization: 40, ResetsAt: start.Add(time.Hour), At: start.Add(-time.Hour)},
		"seven_day":      {Utilization: 90, ResetsAt: start.Add(time.Hour), At: start.Add(-time.Hour)},
		"seven_day_opus": {Utilization: 5, At: start.Add(-time.Hour)},
		"served":         {Utilization: 1, At: start.Add(time.Second)}, // a request during the check
	}
	// After an early reset the check reports the weekly window with no reset time yet.
	checked := map[string]usageWindow{"seven_day": {Utilization: 0, At: start.Add(2 * time.Second)}, "five_hour": {Utilization: 2, At: start.Add(2 * time.Second)}}
	got := mergeChecked(prev, checked, start)
	if _, ok := got["seven_day_opus"]; ok {
		t.Fatal("a window the check no longer reports must go")
	}
	if w := got["seven_day"]; w.Utilization != 0 || !w.ResetsAt.IsZero() {
		t.Fatalf("the old reset time must not survive the check: %+v", w)
	}
	if got["served"].Utilization != 1 || got["five_hour"].Utilization != 2 {
		t.Fatalf("got %+v", got)
	}
	if _, ok := prev["seven_day_opus"]; !ok {
		t.Fatal("the input map was changed")
	}
}

func TestHistoryKeepsResetTimesWhenMergingABucket(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	at := time.Now().Truncate(historyBucket).Add(time.Minute)
	reset := at.Add(48 * time.Hour)
	acc := accountState{ID: "a", Label: "a@example.com", Windows: map[string]usageWindow{
		"seven_day": {Utilization: 10, ResetsAt: reset}, "five_hour": {Utilization: 3, ResetsAt: at.Add(time.Hour)}}}
	history.add(acc, at)
	acc.Windows = map[string]usageWindow{"seven_day": {Utilization: 11, ResetsAt: reset}}
	history.add(acc, at.Add(time.Minute))
	history.mu.Lock()
	defer history.mu.Unlock()
	list := history.accounts[historyKey(acc)]
	if len(list) != 1 || list[0].R["five_hour"] != at.Add(time.Hour).Unix() || list[0].U["seven_day"] != 11 {
		t.Fatalf("merged bucket %+v", list)
	}
}

func TestRetryLimitCountsEveryFailureKind(t *testing.T) {
	// Failures that alternate between kinds still use up the quick retries.
	a := accountState{Problem: problemOther, FailCount: 1, FailStreak: retryChecks + 1}
	if a.retrySoon() {
		t.Fatal("alternating failures must not retry every two minutes forever")
	}
	a.clearProblem()
	if a.FailStreak != 0 {
		t.Fatal("a success resets the streak")
	}
}

func TestRateLimitedRequestShowsCoolingDownAtOnce(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{
		"a": {ID: "a", Label: "a@example.com", Problem: problemUnauthorized, FailCount: 1},
		"b": {ID: "b", Label: "b@example.com"},
	}
	state.mu.Unlock()
	raw, _ := json.Marshal(pluginapi.UsageRecord{Provider: "claude", AuthID: "a", RequestedAt: now, Failed: true,
		Failure: pluginapi.UsageFailure{StatusCode: http.StatusTooManyRequests}})
	handleUsage(raw)
	state.mu.RLock()
	a := state.accounts["a"]
	state.mu.RUnlock()
	if !a.Unavailable {
		t.Fatal("a rate-limited account shows as cooling down at once")
	}
	if a.Problem != problemUnauthorized {
		t.Fatal("a failed request must not clear a failed check")
	}
	if servedCount("a") != 0 {
		t.Fatal("a failed request is not counted as sent")
	}
	// The proxy offers the account again once the cooldown is over.
	markOffered([]pluginapi.SchedulerAuthCandidate{{ID: "a", Provider: "claude"}, {ID: "b", Provider: "claude"}})
	state.mu.RLock()
	a = state.accounts["a"]
	state.mu.RUnlock()
	if a.Unavailable {
		t.Fatal("an offered account is no longer cooling down")
	}
}

func TestCooldownIsClearedOnlyAfterAFullLimitReset(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	host := &fakeHost{}
	state.host = host
	now := time.Now()
	start := now.Add(-time.Second) // when the check started
	room := accountState{ID: "a", AuthIndex: "1", Unavailable: true, FetchedAt: now, Windows: map[string]usageWindow{
		allModelsWindow: {Utilization: 41, ResetsAt: now.Add(48 * time.Hour)}, fiveHourWindow: {Utilization: 9, ResetsAt: now.Add(time.Hour)}}}

	// A cooldown the readings never explained (they showed room all along) is left alone.
	state.clearStaleCooldown(room, false, start, now)
	if len(host.resets) != 0 {
		t.Fatal("an unexplained cooldown must be left to the proxy")
	}
	// A failed reset is not throttled, so the next check tries again.
	host.resetErr = errors.New("host busy")
	state.clearStaleCooldown(room, true, start, now)
	host.resetErr = nil
	state.clearStaleCooldown(room, true, start, now)
	if len(host.resets) != 2 {
		t.Fatalf("resets = %v; a failed reset must be retried", host.resets)
	}
	// After a full limit reset early it is cleared, then not again within cooldownClearEvery.
	state.clearStaleCooldown(room, true, start, now.Add(time.Minute))
	if len(host.resets) != 2 {
		t.Fatalf("resets = %v; cleared again too soon", host.resets)
	}
}

func TestRateLimitHeadersMarkTheLimitFull(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", Label: "a@example.com"}}
	state.mu.Unlock()
	h := http.Header{}
	h.Set("Anthropic-Ratelimit-Unified-7d-Utilization", "0.97")
	h.Set("Anthropic-Ratelimit-Unified-7d-Status", "rejected")
	h.Set("Anthropic-Ratelimit-Unified-7d-Reset", strconv.FormatInt(now.Add(72*time.Hour).Unix(), 10))
	h.Set("Anthropic-Ratelimit-Unified-5h-Utilization", "0.2")
	raw, _ := json.Marshal(pluginapi.UsageRecord{Provider: "claude", AuthID: "a", RequestedAt: now, Failed: true,
		Failure: pluginapi.UsageFailure{StatusCode: http.StatusTooManyRequests}, ResponseHeaders: h})
	handleUsage(raw)
	acc := snapshotAccounts()["a"]
	if !acc.Unavailable || !acc.exhausted(now) || acc.Windows[fiveHourWindow].Utilization != 20 {
		t.Fatalf("a refusal on the weekly limit marks it full and cooling down: %+v", acc)
	}
}

func TestRenewingKeepsQuickRetriesAfterOtherFailures(t *testing.T) {
	a := accountState{Problem: problemRenewing, FailCount: 3, FailStreak: retryChecks + 2}
	if !a.retrySoon() {
		t.Fatal("a token being renewed is retried soon until it counts as expired")
	}
	a.FailCount = renewingChecks + 1
	if a.retrySoon() {
		t.Fatal("the quick retries stop once renewing has run its course")
	}
}

func TestLateRefusalDoesNotUndoANewerPick(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", AvailabilityAt: now}} // offered by a pick just now
	state.mu.Unlock()
	markRateLimited("a", nil, now.Add(-10*time.Second)) // the refusal happened before that pick
	if snapshotAccounts()["a"].Unavailable {
		t.Fatal("a refusal older than the last pick must not mark the account cooling down")
	}
}

func TestStaleResetIsNotBorrowed(t *testing.T) {
	now := time.Now()
	old := map[string]usageWindow{"five_hour": {Utilization: 50, ResetsAt: now.Add(-time.Minute), At: now.Add(-2 * time.Hour)}}
	fresh := map[string]usageWindow{"five_hour": {Utilization: 100, At: now}}
	if got := mergeWindows(old, fresh)["five_hour"]; !got.ResetsAt.IsZero() {
		t.Fatalf("a reset that had already passed was borrowed: %+v", got)
	}
}

func TestRefusalBeforeAPickArrivingAfterItIsIgnored(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	refused := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a"}}
	state.mu.Unlock()
	// The cooldown ended and a pick offered the account before the refusal's record came in.
	markOffered([]pluginapi.SchedulerAuthCandidate{{ID: "a", Provider: "claude"}})
	markRateLimited("a", nil, refused)
	if snapshotAccounts()["a"].Unavailable {
		t.Fatal("a refusal from before the last pick must not pause the account")
	}
}

func entry(id string) pluginapi.HostAuthFileEntry {
	return pluginapi.HostAuthFileEntry{ID: id, AuthIndex: id, Name: id + ".json", Provider: "claude"}
}

func TestServedRequestDuringACheck(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	start := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{
		"a": {ID: "a", Problem: problemOther, FailCount: 1, LoginExpired: true, Windows: map[string]usageWindow{
			"seven_day_opus": {Utilization: 5, At: start.Add(-time.Hour)}}},
		"b": {ID: "b", Problem: problemOther, FailCount: 1, FailStreak: 1},
		"c": {ID: "c"},
	}
	state.mu.Unlock()
	// a: a request is served while its check is in flight, then the check succeeds.
	applyHeaderWindows("a", map[string]usageWindow{"seven_day": {Utilization: 9, At: start.Add(time.Second)}}, start.Add(time.Second))
	state.applyCheck(entry("a"), start, map[string]usageWindow{"seven_day": {Utilization: 10, At: start.Add(2 * time.Second)}}, nil)
	// b: nothing served, the check fails again.
	state.applyCheck(entry("b"), start, nil, errors.New("network down"))
	// c: a request is served while its check is in flight, then the check fails.
	applyHeaderWindows("c", map[string]usageWindow{"seven_day": {Utilization: 3, At: start.Add(time.Second)}}, start.Add(time.Second))
	state.applyCheck(entry("c"), start, nil, errors.New("network down"))

	got := snapshotAccounts()
	a := got["a"]
	if a.LoginExpired || a.Problem != problemNone {
		t.Fatalf("a good check clears the problem: %+v", a)
	}
	if _, ok := a.Windows["seven_day_opus"]; ok || a.Windows["seven_day"].Utilization != 10 {
		t.Fatalf("the check is the authority for its windows: %+v", a.Windows)
	}
	if b := got["b"]; b.Problem != problemOther || b.FailCount != 2 || b.FailStreak != 2 {
		t.Fatalf("a repeated failure is counted: %+v", b)
	}
	if c := got["c"]; c.Problem != problemNone || c.Windows["seven_day"].Utilization != 3 {
		t.Fatalf("a request served during the check outdates its failure: %+v", c)
	}
}

func TestListingKeepsCooldownChangesSeenSinceItWasRead(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	listedAt := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a"}, "b": {ID: "b", Unavailable: true}}
	state.mu.Unlock()
	// After the list was read, a was refused and b was offered by a pick.
	markRateLimited("a", nil, listedAt.Add(time.Second))
	markOffered([]pluginapi.SchedulerAuthCandidate{{ID: "b", Provider: "claude"}})
	b := entry("b")
	b.Unavailable = true
	state.applyListing(entry("a"), listedAt)
	state.applyListing(b, listedAt)
	got := snapshotAccounts()
	if !got["a"].Unavailable || got["b"].Unavailable {
		t.Fatalf("updates newer than the listing were lost: %+v", got)
	}
	// A later listing is newer than both, so it wins.
	state.applyListing(b, time.Now().Add(time.Second))
	if !snapshotAccounts()["b"].Unavailable {
		t.Fatal("a newer listing must be applied")
	}
}

func TestFailedCheckKeepsNewerReadings(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	start := time.Now()
	old := start.Add(-time.Hour)
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", FetchedAt: old,
		Windows: map[string]usageWindow{"seven_day": {Utilization: 30, At: old}}}}
	state.mu.Unlock()
	// A record from just before the check arrives while it runs; then the check fails. (The
	// old whole-map refresh lost this reading, because the failed check carried the old one.)
	markRateLimited("a", map[string]usageWindow{"seven_day": {Utilization: 35, At: start.Add(-time.Second)}}, start.Add(-time.Second))
	state.applyCheck(entry("a"), start, nil, errors.New("network down"))
	acc := snapshotAccounts()["a"]
	if got := acc.Windows["seven_day"].Utilization; got != 35 || acc.Problem != problemOther {
		t.Fatalf("utilization = %v, problem = %v; the newer reading must be kept when the check fails", got, acc.Problem)
	}
}

func TestNewAccountIsAddedByTheListing(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	e := entry("a")
	e.Email, e.Disabled = "a@example.com", true
	if state.applyListing(e, time.Now()) {
		t.Fatal("a new account cannot have been full")
	}
	acc, ok := snapshotAccounts()["a"]
	if !ok || acc.Label != "a@example.com" || !acc.Disabled {
		t.Fatalf("listed account %+v", acc)
	}
	// Request records and picks for an account the refresh has not listed are ignored.
	applyHeaderWindows("x", map[string]usageWindow{"seven_day": {Utilization: 1, At: time.Now()}}, time.Now())
	markOffered([]pluginapi.SchedulerAuthCandidate{{ID: "y", Provider: "claude"}})
	if len(snapshotAccounts()) != 1 {
		t.Fatal("unknown accounts must not be added")
	}
}

func TestNoRoutingUntilEveryAccountWasChecked(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts["a"] = accountState{ID: "a", Windows: map[string]usageWindow{"seven_day": {ResetsAt: now.Add(time.Hour)}}}
	state.mu.Unlock()
	req, _ := json.Marshal(pluginapi.SchedulerPickRequest{Candidates: []pluginapi.SchedulerAuthCandidate{cand("a", 0), cand("b", 0)}})
	handled := func() bool {
		raw, err := pick(req)
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Result pluginapi.SchedulerPickResponse `json:"result"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		return env.Result.Handled
	}
	// The first refresh has checked a but not b yet.
	state.checkedAll.Store(false)
	if handled() {
		t.Fatal("a pick during the first refresh must use the normal routing")
	}
	state.checkedAll.Store(true)
	if !handled() {
		t.Fatal("once every account was checked, the plugin picks")
	}
}

func TestPageAgreesWithPick(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	w := func(d time.Duration) map[string]usageWindow {
		return map[string]usageWindow{allModelsWindow: {Utilization: 10, ResetsAt: now.Add(d)}, fiveHourWindow: {Utilization: 0}}
	}
	state.mu.Lock()
	state.accounts = map[string]accountState{
		"a": {ID: "a", Label: "a@example.com", Windows: w(time.Hour), Unavailable: true, AvailabilityAt: now}, // paused
		"b": {ID: "b", Label: "b@example.com", Windows: w(2 * time.Hour)},
		"c": {ID: "c", Label: "c@example.com", Windows: w(3 * time.Hour)},
	}
	state.mu.Unlock()
	hero := func() string {
		page := string(renderPage("", now))
		h := page[strings.Index(page, `id="inuse-title"`):]
		return h[strings.Index(h, ">")+1 : strings.Index(h, "</h2>")]
	}
	picked := func() string {
		// The proxy offers only the accounts it is not holding back.
		req, _ := json.Marshal(pluginapi.SchedulerPickRequest{Candidates: []pluginapi.SchedulerAuthCandidate{cand("b", 0), cand("c", 0)}})
		raw, err := pick(req)
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Result pluginapi.SchedulerPickResponse `json:"result"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		return env.Result.AuthID
	}
	// During the first refresh pick leaves routing to the proxy, and the page says so.
	state.checkedAll.Store(false)
	if id, got := picked(), hero(); id != "" || got != "Checking accounts" {
		t.Fatalf("first check: pick = %q, hero = %q", id, got)
	}
	state.checkedAll.Store(true)
	if id, got := picked(), hero(); id != "b" || got != "b@example.com" {
		t.Fatalf("pick = %q, page shows %q in use", id, got)
	}
}

func TestUnusedSoon(t *testing.T) {
	now := time.Now()
	acc := func(util float64, resets time.Duration) accountState {
		return accountState{Windows: map[string]usageWindow{allModelsWindow: {Utilization: util, ResetsAt: now.Add(resets)}}}
	}
	cases := []struct {
		name string
		acc  accountState
		p    pace
		left float64
		proj bool
		ok   bool
	}{
		{"resets soon, pace unknown", acc(60, 6*time.Hour), pace{}, 40, false, true},
		{"resets soon, pace leaves some", acc(60, 6*time.Hour), pace{Known: true, Unused: 25}, 25, true, true},
		{"exactly the minimum, at the window edge", acc(90, unusedWarnWithin-time.Minute), pace{}, 10, false, true},
		{"just past the window", acc(10, unusedWarnWithin+time.Minute), pace{}, 0, false, false},
		{"full", acc(100, 6*time.Hour), pace{Known: true, Full: true}, 0, true, false},
		{"resets soon, on pace to use it all", acc(60, 6*time.Hour), pace{Known: true, Unused: 2}, 2, true, false},
		{"resets soon, runs out first", acc(60, 6*time.Hour), pace{Known: true, RunsOutAt: now.Add(time.Hour)}, 0, true, false},
		{"resets far off", acc(10, 3*24*time.Hour), pace{}, 0, false, false},
		{"already reset", acc(10, -time.Minute), pace{}, 0, false, false},
	}
	for _, c := range cases {
		left, proj, ok := unusedSoon(c.acc, c.p, now)
		if ok != c.ok || (ok && (left != c.left || proj != c.proj)) {
			t.Errorf("%s: left = %v, projected = %v, ok = %v; want %v, %v, %v", c.name, left, proj, ok, c.left, c.proj, c.ok)
		}
	}
	expired, disabled := acc(10, time.Hour), acc(10, time.Hour)
	expired.LoginExpired, disabled.Disabled = true, true
	for _, a := range []accountState{expired, disabled} {
		if _, _, ok := unusedSoon(a, pace{}, now); ok {
			t.Errorf("an account that can't be used is not worth a warning: %+v", a)
		}
	}
}

func TestPageWarnsAboutUnusedQuotaAndLinksToLogin(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{
		"soon":    {ID: "soon", Label: "soon@example.com", Windows: map[string]usageWindow{allModelsWindow: {Utilization: 55, ResetsAt: now.Add(5 * time.Hour)}}},
		"later":   {ID: "later", Label: "later@example.com", Windows: map[string]usageWindow{allModelsWindow: {Utilization: 5, ResetsAt: now.Add(96 * time.Hour)}}},
		"expired": {ID: "expired", Label: "expired@example.com", LoginExpired: true},
	}
	state.mu.Unlock()
	page := string(renderPage("", now))
	// The account that resets soon is the one in use, so its warning sits in the hero, once.
	if strings.Contains(page, `class="notice unused"`) {
		t.Fatal("the account in use carries its unused-quota warning in the hero, not as a notice")
	}
	i := strings.Index(page, `class="hero-warn"`)
	if i < 0 || strings.Count(page, `class="hero-warn"`) != 1 {
		t.Fatal("want one unused-quota warning, for the account that resets soon")
	}
	hero := page[strings.Index(page, `class="hero"`):i]
	warning := page[i : i+strings.Index(page[i:], "</p>")]
	if !strings.Contains(hero, "soon@example.com") || !strings.Contains(warning, "45% of its weekly limit is still unused") || !strings.Contains(warning, "Requests go to it first.") {
		t.Fatalf("hero = %s, warning = %s", hero, warning)
	}
	if !strings.Contains(page, `href="/management.html#/oauth" data-panel="#/oauth" target="_top">Log in again</a>`) {
		t.Fatal("the expired-login notice needs a link to the login page")
	}
}

func TestOnlyTheManagementRouteServesAccountData(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	currentConfig.Store(pluginConfig{HistoryDir: `C:\Users\someone\history`})
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", Label: "private@example.com",
		Windows: map[string]usageWindow{allModelsWindow: {Utilization: 10, ResetsAt: now.Add(time.Hour)}}}}
	state.mu.Unlock()
	serve := func(path string) string {
		req, _ := json.Marshal(managementRequest{Method: http.MethodGet, Path: path})
		raw, err := handleResource(req)
		if err != nil {
			t.Fatal(err)
		}
		var env struct {
			Result managementResponse `json:"result"`
		}
		if err := json.Unmarshal(raw, &env); err != nil {
			t.Fatal(err)
		}
		return string(env.Result.Body)
	}
	shell := serve("/v0/resource/plugins/" + pluginName + resourcePath)
	for _, private := range []string{"private@example.com", "someone"} {
		if strings.Contains(shell, private) {
			t.Fatalf("the unauthenticated page leaks %q", private)
		}
	}
	if !strings.Contains(shell, `id="keyform"`) || !strings.Contains(shell, dataPath) {
		t.Fatal("the shell must load the data from the management route")
	}
	if page := serve(dataPath); !strings.Contains(page, "private@example.com") {
		t.Fatal("the management route serves the account data")
	}
}

func TestRegistersTheDataRoute(t *testing.T) {
	raw, err := handleMethod(pluginabi.MethodManagementRegister, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"Path":"`+dataPath+`"`) || !strings.Contains(string(raw), `"Path":"`+resourcePath+`"`) {
		t.Fatalf("registration = %s", raw)
	}
}

func TestStatusPageIsSplitIntoTabs(t *testing.T) {
	phoneFixture(t)
	now := time.Now()
	handleUsage(usageRecord("a", "claude-opus-4-8", now, pluginapi.UsageDetail{InputTokens: 100, OutputTokens: 200}))
	page := string(renderPage("", now))
	section := func(id string) string {
		start := strings.Index(page, `id="`+id+`"`)
		if start < 0 {
			t.Fatalf("no %s", id)
		}
		end := strings.Index(page[start:], "<!-- /"+id+" -->")
		if end < 0 {
			t.Fatalf("%s is not closed", id)
		}
		return page[start : start+end]
	}
	for _, tab := range []string{"tab-overview", "tab-this-week", "tab-phone", "tab-about"} {
		if !strings.Contains(page, `id="`+tab+`" role="tab"`) {
			t.Errorf("missing %s", tab)
		}
	}
	overview := section("view-overview")
	for _, want := range []string{`class="hero"`, `<table`, "API value", `class="more cost-more"`, "Show per account (1)"} {
		if !strings.Contains(overview, want) {
			t.Errorf("overview lacks %q", want)
		}
	}
	if !strings.Contains(section("view-this-week"), `class="weeks"`) {
		t.Error("the charts belong to This week")
	}
	if !strings.Contains(section("view-phone"), `id="phone"`) {
		t.Error("the QR section belongs to Phone")
	}
	about := section("view-about")
	for _, want := range []string{`<details class="topic"`, "How it picks", `id="update-check"`, `id="motion"`} {
		if !strings.Contains(about, want) {
			t.Errorf("about lacks %q", want)
		}
	}
	if strings.Contains(page, "popovertarget") {
		t.Error("the info popover is gone")
	}
	// Only Overview shows before the script picks the remembered tab.
	for _, id := range []string{"view-this-week", "view-phone", "view-about"} {
		if !strings.Contains(section(id), " hidden") {
			t.Errorf("%s is not hidden at first", id)
		}
	}

	phone := phoneGet(t, "/data", phoneTokens.current(loadedConfig().phonePath())).Body.String()
	if strings.Contains(phone, `role="tab"`) || !strings.Contains(phone, "Show per account (1)") {
		t.Error("the phone view has no tabs but keeps the per-account disclosure")
	}
}

func TestWeekTabExplainsWhenThereAreNoCharts(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	page := string(renderPage("", time.Now()))
	if !strings.Contains(page, "No weekly usage to chart yet") {
		t.Fatal("an empty This week tab must say why")
	}
}
