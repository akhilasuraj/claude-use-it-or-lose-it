package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// When the store updates the plugin, the proxy loads the new version and keeps the old one
// loaded as "retired", without ever shutting it down. The old copy's background checks would
// go on next to the new one's: it would keep calling Anthropic, writing the history with its
// own view and, worst, clearing cooldowns with its own (possibly older and buggy) rules. A Go
// library cannot be unloaded, so each copy writes its claim to a small file when it registers,
// and a copy that finds a newer claim from the same process stands down. The proxy configures only
// the copy it uses, so being configured again (after a failed update) ends that.

const instanceFile = "instance.json"

type instanceClaim struct {
	PID     int       `json:"pid"`
	ID      string    `json:"id"`
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

var (
	instanceID   = newInstanceID()
	claimPath    atomic.Value // string: where this copy wrote its claim
	standingDown atomic.Bool
)

func newInstanceID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// claimInstance records this copy as the active one, next to the history file. It reports whether
// this copy had stood down.
func claimInstance(historyPath string) (resumed bool) {
	path := filepath.Join(filepath.Dir(historyPath), instanceFile)
	claimPath.Store(path)
	data, err := json.Marshal(instanceClaim{PID: os.Getpid(), ID: instanceID, Version: pluginVersion, At: time.Now().UTC()})
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o700)
	}
	if err == nil {
		err = os.WriteFile(path, data, 0o600)
	}
	if err != nil {
		hostLog("warn", pluginName+": could not record the active plugin copy", map[string]any{"error": err.Error()})
	}
	return standingDown.Swap(false)
}

// superseded reports whether a newer copy of the plugin in this same proxy process has taken
// over. Once it has, this copy stays stood down until the proxy configures it again. A claim from another process (a second proxy
// sharing the folder) or an unreadable file changes nothing.
func superseded() bool {
	if standingDown.Load() {
		return true
	}
	path, _ := claimPath.Load().(string)
	if path == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var c instanceClaim
	if json.Unmarshal(data, &c) != nil || c.PID != os.Getpid() || c.ID == "" || c.ID == instanceID {
		return false
	}
	if standingDown.CompareAndSwap(false, true) {
		hostLog("info", pluginName+": a newer copy of the plugin is running, so this one stops its checks", map[string]any{"version": pluginVersion, "newer_version": c.Version})
	}
	return true
}
