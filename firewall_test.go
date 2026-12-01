package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestFirewallVerdict(t *testing.T) {
	allow := func(profile, proto string) fwRule { return fwRule{Action: "Allow", Profile: profile, Protocol: proto} }
	block := func(profile string) fwRule { return fwRule{Action: "Block", Profile: profile, Protocol: "TCP"} }
	for _, c := range []struct {
		name string
		r    fwReport
		want fwState
	}{
		{"allowed on its network", fwReport{Category: "Private", Rules: []fwRule{allow("Private, Public", "TCP")}}, fwAllowed},
		{"allowed for any profile and protocol", fwReport{Category: "Public", Rules: []fwRule{allow("Any", "Any")}}, fwAllowed},
		{"allowed only on other networks", fwReport{Category: "Public", Rules: []fwRule{allow("Private", "TCP")}}, fwMissing},
		{"UDP only", fwReport{Category: "Private", Rules: []fwRule{allow("Private", "UDP")}}, fwMissing},
		{"no rule yet", fwReport{Category: "Private"}, fwMissing},
		{"a block wins", fwReport{Category: "Private", Rules: []fwRule{allow("Any", "TCP"), block("Private")}}, fwBlocked},
		{"domain network", fwReport{Category: "DomainAuthenticated", Rules: []fwRule{allow("Domain", "TCP")}}, fwAllowed},
		{"network unknown", fwReport{Rules: []fwRule{allow("Any", "TCP")}}, fwUnknown},
	} {
		if got := firewallVerdict(c.r); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func setFirewall(t *testing.T, s fwState) {
	t.Helper()
	firewall.mu.Lock()
	firewall.state, firewall.ip, firewall.port, firewall.at = s, "192.168.1.23", defaultPhonePort, time.Now()
	firewall.mu.Unlock()
	t.Cleanup(func() {
		firewall.mu.Lock()
		firewall.state, firewall.ip, firewall.at, firewall.asking, firewall.result = fwUnknown, "", time.Time{}, false, ""
		firewall.mu.Unlock()
	})
}

func phoneSectionWith(t *testing.T) string {
	t.Helper()
	phoneFixture(t)
	lanAddresses = func() []string { return []string{"192.168.1.23"} }
	t.Cleanup(func() { lanAddresses = findLANAddresses })
	phoneSrv.mu.Lock()
	phoneSrv.listening, phoneSrv.port = true, defaultPhonePort
	phoneSrv.mu.Unlock()
	t.Cleanup(func() {
		phoneSrv.mu.Lock()
		phoneSrv.listening, phoneSrv.port = false, 0
		phoneSrv.mu.Unlock()
	})
	return string(renderPage("", time.Now()))
}

func TestStatusPageOffersToAllowTheFirewall(t *testing.T) {
	for _, s := range []fwState{fwBlocked, fwMissing} {
		setFirewall(t, s)
		if page := phoneSectionWith(t); !strings.Contains(page, `class="btn allow-firewall"`) {
			t.Errorf("state %v: no Allow button", s)
		}
	}
	for _, s := range []fwState{fwAllowed, fwUnknown} {
		setFirewall(t, s)
		if page := phoneSectionWith(t); strings.Contains(page, `class="btn allow-firewall"`) {
			t.Errorf("state %v: Allow button shown", s)
		}
	}
}

func TestAllowFirewallAsksWindowsOnce(t *testing.T) {
	phoneFixture(t)
	setFirewall(t, fwBlocked)
	calls := make(chan int, 4)
	release := make(chan error)
	allowFirewallFn = func(port int) error { calls <- port; return <-release }
	checkFirewallFn = func(string) (fwReport, error) {
		return fwReport{Category: "Private", Rules: []fwRule{{Action: "Allow", Profile: "Any", Protocol: "TCP"}}}, nil
	}
	t.Cleanup(func() { allowFirewallFn, checkFirewallFn = allowFirewall, checkFirewall })

	ask := func() {
		req, _ := json.Marshal(managementRequest{Method: http.MethodGet, Path: dataPath, Query: map[string][]string{"action": {"allow-firewall"}}})
		if _, err := handleResource(req); err != nil {
			t.Fatal(err)
		}
	}
	ask()
	ask() // a second click while Windows is still asking does nothing
	if port := <-calls; port != defaultPhonePort {
		t.Fatalf("asked for port %d", port)
	}
	release <- nil
	waitFor(t, func() bool {
		firewall.mu.Lock()
		defer firewall.mu.Unlock()
		return !firewall.asking && firewall.state == fwAllowed
	})
	if len(calls) != 0 {
		t.Fatal("Windows was asked twice")
	}
}
