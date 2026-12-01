package main

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func phoneFixture(t *testing.T) {
	t.Helper()
	resetGlobals(t)
	t.Cleanup(func() { resetGlobals(t) })
	checkFirewallFn = func(string) (fwReport, error) { return fwReport{}, errFirewallUnsupported }
	t.Cleanup(func() { checkFirewallFn = checkFirewall })
	currentConfig.Store(pluginConfig{HistoryDir: t.TempDir(), PhoneAccess: true})
	now := time.Now()
	state.mu.Lock()
	state.accounts = map[string]accountState{"a": {ID: "a", Label: "private@example.com",
		Windows: map[string]usageWindow{allModelsWindow: {Utilization: 10, ResetsAt: now.Add(time.Hour)}}}}
	state.mu.Unlock()
}

func phoneGet(t *testing.T, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	phoneHandler().ServeHTTP(rec, req)
	return rec
}

func TestPhoneDataNeedsThePhoneToken(t *testing.T) {
	phoneFixture(t)
	token := phoneTokens.current(loadedConfig().phonePath())
	if len(token) < 20 {
		t.Fatalf("token %q is too short to guess-proof", token)
	}
	for _, bad := range []string{"", "wrong", token[:len(token)-1]} {
		rec := phoneGet(t, "/data", bad)
		if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "private@example.com") {
			t.Fatalf("token %q: status %d", bad, rec.Code)
		}
	}
	rec := phoneGet(t, "/data", token)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "private@example.com") {
		t.Fatalf("right token: status %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("the stats must not be cached by the browser")
	}
}

func TestPhoneShellCarriesNoAccountData(t *testing.T) {
	phoneFixture(t)
	token := phoneTokens.current(loadedConfig().phonePath())
	rec := phoneGet(t, "/", "")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || strings.Contains(body, "private@example.com") || strings.Contains(body, token) {
		t.Fatalf("shell: status %d, leaks data or the token", rec.Code)
	}
	if !strings.Contains(body, `rel="manifest"`) || rec.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("the shell links its manifest and sets a content security policy")
	}
	for _, p := range []string{"/manifest.webmanifest", "/icon.svg"} {
		if phoneGet(t, p, "").Code != http.StatusOK {
			t.Fatalf("%s is missing", p)
		}
	}
	if phoneGet(t, "/status", "").Code != http.StatusNotFound {
		t.Fatal("the phone port serves only the phone page")
	}
}

func TestPhoneViewLeavesOutPCOnlyParts(t *testing.T) {
	phoneFixture(t)
	body := phoneGet(t, "/data", phoneTokens.current(loadedConfig().phonePath())).Body.String()
	for _, pcOnly := range []string{"Refresh now", `id="info"`, "management.html", `class="weeks"`, `id="phone"`} {
		if strings.Contains(body, pcOnly) {
			t.Errorf("the phone view contains %q", pcOnly)
		}
	}
	for _, want := range []string{`id="app"`, `class="hero"`, "API value"} {
		if !strings.Contains(body, want) {
			t.Errorf("the phone view lacks %q", want)
		}
	}
}

func TestNewPhoneLinkRefusesTheOldOne(t *testing.T) {
	phoneFixture(t)
	path := loadedConfig().phonePath()
	old := phoneTokens.current(path)
	req, _ := json.Marshal(managementRequest{Method: http.MethodGet, Path: dataPath, Query: map[string][]string{"action": {"new-phone-link"}}})
	if _, err := handleResource(req); err != nil {
		t.Fatal(err)
	}
	fresh := phoneTokens.current(path)
	if fresh == old {
		t.Fatal("the token was not replaced")
	}
	if phoneGet(t, "/data", old).Code != http.StatusUnauthorized || phoneGet(t, "/data", fresh).Code != http.StatusOK {
		t.Fatal("only the new token opens the stats")
	}
	// The token survives a restart: it is read back from the file.
	phoneTokens.mu.Lock()
	phoneTokens.path, phoneTokens.token = "", ""
	phoneTokens.mu.Unlock()
	if phoneTokens.current(path) != fresh {
		t.Fatal("the token was not kept on disk")
	}
}

func TestStatusPageShowsThePhoneLink(t *testing.T) {
	phoneFixture(t)
	lanAddresses = func() []string { return []string{"192.168.1.23", "10.0.0.7"} }
	t.Cleanup(func() { lanAddresses = findLANAddresses })
	phoneSrv.mu.Lock()
	phoneSrv.listening, phoneSrv.port, phoneSrv.err = true, defaultPhonePort, ""
	phoneSrv.mu.Unlock()
	t.Cleanup(func() {
		phoneSrv.mu.Lock()
		phoneSrv.listening, phoneSrv.err = false, ""
		phoneSrv.mu.Unlock()
	})
	token := phoneTokens.current(loadedConfig().phonePath())
	page := string(renderPage("", time.Now()))
	for _, want := range []string{`id="phone"`, `<svg class="qr"`, "http://192.168.1.23:8318/#t=" + token, "10.0.0.7", "new-phone-link"} {
		if !strings.Contains(page, want) {
			t.Errorf("status page lacks %q", want)
		}
	}

	currentConfig.Store(pluginConfig{HistoryDir: t.TempDir()})
	page = string(renderPage("", time.Now()))
	if strings.Contains(page, `<svg class="qr"`) || !strings.Contains(page, keyPhone) {
		t.Fatal("with phone access off the page explains how to turn it on, without a QR code")
	}
}

func TestPickLANAddresses(t *testing.T) {
	got := pickLANAddresses([]ifaceAddr{
		{Name: "vEthernet (WSL)", Up: true, IP: net.ParseIP("172.20.0.1")},
		{Name: "Loopback", Up: true, Loopback: true, IP: net.ParseIP("127.0.0.1")},
		{Name: "Ethernet", Up: true, IP: net.ParseIP("10.0.0.7")},
		{Name: "Wi-Fi", Up: true, IP: net.ParseIP("192.168.1.23")},
		{Name: "Wi-Fi", Up: true, IP: net.ParseIP("fe80::1")},
		{Name: "Tailscale", Up: true, IP: net.ParseIP("100.101.1.2")},
		{Name: "Ethernet 2", Up: false, IP: net.ParseIP("192.168.5.5")},
		{Name: "Public", Up: true, IP: net.ParseIP("8.8.8.8")},
	})
	if strings.Join(got, ",") != "192.168.1.23,10.0.0.7" {
		t.Fatalf("addresses = %v", got)
	}
}

func TestParsePhoneConfig(t *testing.T) {
	cfg, err := parseConfig([]byte("\"Phone access on your network\": true\n\"Phone access port\": 9000\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.PhoneAccess || cfg.phonePort() != 9000 {
		t.Fatalf("parsed %+v", cfg)
	}
	off, _ := parseConfig([]byte("enabled: true\n\"Phone access port\": 80\n"))
	if off.PhoneAccess || off.phonePort() != defaultPhonePort {
		t.Fatalf("defaults parsed as %+v", off)
	}
}

// A copy of the plugin that a newer one replaced hands the port over.
func TestPhoneServerStartsAndStandsDown(t *testing.T) {
	phoneFixture(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	cfg := loadedConfig()
	cfg.PhonePort = port
	currentConfig.Store(cfg)
	phoneCheckEvery = 50 * time.Millisecond
	t.Cleanup(func() { phoneCheckEvery = 5 * time.Second; stopPhoneServer() })

	syncPhoneServer(cfg)
	waitFor(t, func() bool { return phoneSrv.status().listening })
	resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()

	standingDown.Store(true)
	waitFor(t, func() bool { return !phoneSrv.status().listening })
	if c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
		c.Close()
		t.Fatal("the stood-down copy still holds the port")
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
