package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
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
