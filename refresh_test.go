package main

import (
	"errors"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// fakeHost is a hostPort for tests: a scripted credential list and usage answers, and a
// record of the cooldowns the plugin asked to reset.
type fakeHost struct {
	mu       sync.Mutex
	entries  []pluginapi.HostAuthFileEntry
	listErr  error
	usage    map[string]map[string]usageWindow
	fetchErr map[string]error
	onFetch  func(authIndex string) // runs during a fetch, to inject what happens meanwhile
	resetErr error
	resets   []string
}

func (h *fakeHost) listAuths() ([]pluginapi.HostAuthFileEntry, error) {
	return h.entries, h.listErr
}

func (h *fakeHost) fetchUsage(authIndex string) (map[string]usageWindow, error) {
	if h.onFetch != nil {
		h.onFetch(authIndex)
	}
	if err := h.fetchErr[authIndex]; err != nil {
		return nil, err
	}
	at := time.Now()
	out := map[string]usageWindow{}
	for k, w := range h.usage[authIndex] {
		w.At = at
		out[k] = w
	}
	return out, nil
}

func (h *fakeHost) resetCooldown(authIndex string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.resets = append(h.resets, authIndex)
	return h.resetErr
}

// refreshWith runs one refresh of the global state against host.
func refreshWith(t *testing.T, host *fakeHost) {
	t.Helper()
	state.host = host
	state.refreshAll()
}

func roomWindows(now time.Time) map[string]usageWindow {
	return map[string]usageWindow{
		allModelsWindow: {Utilization: 20, ResetsAt: now.Add(48 * time.Hour)},
		fiveHourWindow:  {Utilization: 5, ResetsAt: now.Add(time.Hour)},
	}
}

func TestRefreshChecksEveryListedAccount(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	state.checkedAll.Store(false)
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"gone": {ID: "gone"}}
	state.mu.Unlock()
	off := entry("off")
	off.Disabled = true
	host := &fakeHost{
		entries: []pluginapi.HostAuthFileEntry{entry("a"), entry("b"), off},
		usage:   map[string]map[string]usageWindow{"a": roomWindows(now), "b": roomWindows(now)},
	}
	refreshWith(t, host)
	got := snapshotAccounts()
	if _, ok := got["gone"]; ok {
		t.Fatal("an account the proxy no longer lists must be removed")
	}
	for _, id := range []string{"a", "b"} {
		if got[id].FetchedAt.IsZero() || got[id].Windows[allModelsWindow].Utilization != 20 {
			t.Fatalf("%s was not checked: %+v", id, got[id])
		}
	}
	if !got["off"].Disabled || !got["off"].FetchedAt.IsZero() {
		t.Fatalf("a disabled account is listed but not checked: %+v", got["off"])
	}
	if !state.checkedAll.Load() {
		t.Fatal("a complete refresh lets routing start")
	}
	if len(history.accounts) != 2 {
		t.Fatalf("history has %d accounts; want a sample for each checked account", len(history.accounts))
	}
}

func TestRefreshThatCannotListChangesNothing(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	state.checkedAll.Store(false)
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a"}}
	state.mu.Unlock()
	refreshWith(t, &fakeHost{listErr: errors.New("host not ready")})
	if _, ok := snapshotAccounts()["a"]; !ok {
		t.Fatal("a failed listing must not remove accounts")
	}
	state.mu.RLock()
	lastErr := state.lastErr
	state.mu.RUnlock()
	if lastErr == "" || state.checkedAll.Load() {
		t.Fatalf("lastErr = %q, checkedAll = %v", lastErr, state.checkedAll.Load())
	}
}

func TestRefreshStopsBetweenAccounts(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	r := &refresher{accounts: map[string]accountState{"old": {ID: "old"}}, cleared: map[string]time.Time{}, stop: make(chan struct{})}
	host := &fakeHost{
		entries: []pluginapi.HostAuthFileEntry{entry("a"), entry("b")},
		usage:   map[string]map[string]usageWindow{"a": roomWindows(now), "b": roomWindows(now)},
		onFetch: func(string) { close(r.stop) }, // shut down while a is being checked
	}
	r.host = host
	r.refreshAll()
	if _, ok := r.accounts["b"]; ok {
		t.Fatal("no account is checked after a stop")
	}
	if r.accounts["a"].FetchedAt.IsZero() {
		t.Fatal("the check in flight is still recorded")
	}
	if _, ok := r.accounts["old"]; !ok || r.checkedAll.Load() {
		t.Fatal("an unfinished refresh neither removes accounts nor lets routing start")
	}
}

func TestRefreshClearsCooldownAfterEarlyReset(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	full := map[string]usageWindow{
		allModelsWindow: {Utilization: 100, ResetsAt: now.Add(48 * time.Hour), At: now.Add(-time.Hour)},
		fiveHourWindow:  {Utilization: 5, ResetsAt: now.Add(time.Hour), At: now.Add(-time.Hour)},
	}
	state.mu.Lock()
	state.accounts = map[string]accountState{
		"reset": {ID: "reset", Windows: full},             // was full; the check shows room
		"other": {ID: "other", Windows: roomWindows(now)}, // paused for a reason the figures never showed
	}
	state.mu.Unlock()
	paused := func(id string) pluginapi.HostAuthFileEntry {
		e := entry(id)
		e.Unavailable = true
		return e
	}
	host := &fakeHost{
		entries: []pluginapi.HostAuthFileEntry{paused("reset"), paused("other")},
		usage:   map[string]map[string]usageWindow{"reset": roomWindows(now), "other": roomWindows(now)},
	}
	refreshWith(t, host)
	if len(host.resets) != 1 || host.resets[0] != "reset" {
		t.Fatalf("resets = %v; want only the account whose full limit reset early", host.resets)
	}
}

func TestRefreshKeepsARefusalDuringTheCheck(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", Windows: map[string]usageWindow{
		allModelsWindow: {Utilization: 100, ResetsAt: now.Add(48 * time.Hour), At: now.Add(-time.Hour)}}}}
	state.mu.Unlock()
	host := &fakeHost{
		entries: []pluginapi.HostAuthFileEntry{entry("a")},
		usage:   map[string]map[string]usageWindow{"a": roomWindows(now)},
		// Anthropic refuses a request while the check is in flight (which takes a moment).
		onFetch: func(string) {
			time.Sleep(2 * time.Millisecond)
			markRateLimited("a", "m", nil, time.Now())
		},
	}
	refreshWith(t, host)
	if acc := snapshotAccounts()["a"]; !acc.Unavailable || acc.CooldownModel != "m" {
		t.Fatalf("a refusal during the check must survive it: %+v", acc)
	}
	if len(host.resets) != 0 {
		t.Fatalf("resets = %v; the plugin must not lift a cooldown from a refusal during its check", host.resets)
	}
}

// A request refused at a full 5-hour limit, then a usage check that rounds it down to 99:
// the account must stay full and paused, not have its cooldown lifted.
func TestRefreshKeepsALimitTheRefusalShowedFull(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	now := time.Now()
	reset := now.Add(3 * time.Hour)
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", Windows: roomWindows(now)}}
	state.mu.Unlock()
	h := http.Header{}
	h.Set("Anthropic-Ratelimit-Unified-5h-Utilization", "1.0")
	h.Set("Anthropic-Ratelimit-Unified-5h-Reset", strconv.FormatInt(reset.Unix(), 10))
	markRateLimited("a", "m", windowsFromHeaders(h, now.Add(-time.Minute)), now.Add(-time.Minute))
	checked := roomWindows(now)
	checked[fiveHourWindow] = usageWindow{Utilization: 99, ResetsAt: reset.Add(time.Second)}
	e := entry("a")
	e.Unavailable = true
	host := &fakeHost{entries: []pluginapi.HostAuthFileEntry{e}, usage: map[string]map[string]usageWindow{"a": checked}}
	refreshWith(t, host)
	if got := snapshotAccounts()["a"].Windows[fiveHourWindow].Utilization; got != 100 {
		t.Fatalf("5-hour usage = %v; the refusal showed it full", got)
	}
	if len(host.resets) != 0 {
		t.Fatalf("resets = %v; the cooldown from a full limit must stay", host.resets)
	}
}

func TestStillFull(t *testing.T) {
	now := time.Now()
	reset := now.Add(2 * time.Hour)
	full := usageWindow{Utilization: 100, ResetsAt: reset}
	for _, c := range []struct {
		name          string
		prev, checked usageWindow
		want          bool
	}{
		{"lagging check", full, usageWindow{Utilization: 99, ResetsAt: reset}, true},
		{"lagging further", full, usageWindow{Utilization: 96, ResetsAt: reset}, true},
		{"well below full", full, usageWindow{Utilization: 90, ResetsAt: reset}, false},
		{"early reset, same time", full, usageWindow{Utilization: 20, ResetsAt: reset}, false},
		{"new cycle", full, usageWindow{Utilization: 99, ResetsAt: reset.Add(5 * time.Hour)}, false},
		{"no reset time", full, usageWindow{Utilization: 99}, false},
		{"reset passed", usageWindow{Utilization: 100, ResetsAt: now.Add(-time.Minute)}, usageWindow{Utilization: 99, ResetsAt: now.Add(-time.Minute)}, false},
		{"was not full", usageWindow{Utilization: 97, ResetsAt: reset}, usageWindow{Utilization: 96, ResetsAt: reset}, false},
	} {
		if got := stillFull(c.prev, c.checked, now); got != c.want {
			t.Errorf("%s: stillFull = %v, want %v", c.name, got, c.want)
		}
	}
}
