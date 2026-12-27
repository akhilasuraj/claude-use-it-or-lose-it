package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func writeClaim(t *testing.T, path string, c instanceClaim) {
	t.Helper()
	data, _ := json.Marshal(c)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRetiredCopyStandsDown(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	dir := t.TempDir()
	claimInstance(filepath.Join(dir, historyFile))
	claim := filepath.Join(dir, instanceFile)
	if superseded() {
		t.Fatal("a copy that holds the claim must keep running")
	}
	// A second proxy process sharing the folder does not stop this one.
	writeClaim(t, claim, instanceClaim{PID: os.Getpid() + 1, ID: "other-process", At: time.Now()})
	if superseded() {
		t.Fatal("a claim from another process must not stop this copy")
	}
	// A newer copy loaded into this same process does.
	writeClaim(t, claim, instanceClaim{PID: os.Getpid(), ID: "newer", Version: "9.9.9", At: time.Now()})
	if !superseded() {
		t.Fatal("a newer copy in this process must make this one stand down")
	}
	// And it stays stood down, whatever the file says later.
	writeClaim(t, claim, instanceClaim{PID: os.Getpid(), ID: instanceID, At: time.Now()})
	if !superseded() {
		t.Fatal("a stood-down copy must not start again")
	}
}

func TestStoodDownCopyWritesNoFiles(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	dir := t.TempDir()
	history.load(filepath.Join(dir, historyFile))
	history.add(accountState{ID: "a", Label: "a@example.com", Windows: roomWindows(time.Now())}, time.Now())
	standingDown.Store(true)
	history.save()
	if _, err := os.Stat(filepath.Join(dir, historyFile)); !os.IsNotExist(err) {
		t.Fatalf("a stood-down copy wrote the history: %v", err)
	}
}

func TestCooldownOverOnceItsRetryTimePasses(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name string
		acc  accountState
		want bool
	}{
		{"retry time ahead", accountState{Unavailable: true, RetryAfter: now.Add(time.Minute)}, true},
		{"retry time passed, proxy has not noticed yet", accountState{Unavailable: true, RetryAfter: now.Add(-time.Minute)}, false},
		{"refused, retry time unknown", accountState{Unavailable: true}, true},
		{"not held back", accountState{}, false},
	} {
		if got := c.acc.paused(now); got != c.want {
			t.Errorf("%s: paused = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestShownPctNeverPassesFull(t *testing.T) {
	for v, want := range map[float64]string{102: "100%", 99.6: "99%", 100: "100%", 99: "99%", -1: "0%"} {
		if got := shownPct(v); got != want {
			t.Errorf("shownPct(%v) = %q, want %q", v, got, want)
		}
	}
}

// When an update fails after the new copy registered, the proxy goes back to the old copy and
// configures it again. That copy must then check and save as before.
func TestCopyTheProxyGoesBackToResumes(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	dir := t.TempDir()
	raw, _ := json.Marshal(map[string]any{"config_yaml": []byte("\"" + keyHistoryDir + "\": '" + dir + "'\n")})
	if err := configure(raw); err != nil {
		t.Fatal(err)
	}
	writeClaim(t, filepath.Join(dir, instanceFile), instanceClaim{PID: os.Getpid(), ID: "newer", Version: "9.9.9", At: time.Now()})
	if !superseded() {
		t.Fatal("the newer copy's claim must make this one stand down")
	}
	if err := configure(raw); err != nil {
		t.Fatal(err)
	}
	if superseded() {
		t.Fatal("the copy the proxy configured again is still stood down")
	}
	handleUsage(usageRecord("x", "claude-opus-4-8", time.Now(), pluginapi.UsageDetail{InputTokens: 1000}))
	saveAll()
	if _, err := os.Stat(filepath.Join(dir, costFile)); err != nil {
		t.Fatalf("nothing was saved: %v", err)
	}
}

// The loops outlive standing down, so that such a copy can go on with them.
func TestSaveLoopGoesOnAfterStandingDown(t *testing.T) {
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	path := filepath.Join(t.TempDir(), costFile)
	costs.load(path)
	handleUsage(usageRecord("x", "claude-opus-4-8", time.Now(), pluginapi.UsageDetail{InputTokens: 1000}))
	standingDown.Store(true)
	r, ended := &refresher{stop: make(chan struct{})}, make(chan struct{})
	go func() { r.saveLoop(5 * time.Millisecond); close(ended) }()
	defer func() { close(r.stop); <-ended }()
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(path); err == nil {
		t.Fatal("a stood-down copy saved")
	}
	standingDown.Store(false)
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the save loop did not go on")
		}
	}
}
