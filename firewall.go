package main

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Windows Firewall and the phone page. The plugin runs inside CLIProxyAPI, so the firewall
// treats the phone port as CLIProxyAPI's: when Windows has already allowed CLIProxyAPI (it asks
// the first time a program listens on the network), the phone can connect with no extra step.
// When it has not, the status page offers a button that asks Windows, with its usual
// administrator prompt, to allow the phone port from the local network.

type fwState int

const (
	fwUnknown fwState = iota // not Windows, not checked yet, or the check failed
	fwAllowed                // an inbound rule lets phones reach the port
	fwMissing                // no rule covers it yet
	fwBlocked                // a block rule stops it
)

func (s fwState) String() string {
	return [...]string{"unknown", "allowed", "missing", "blocked"}[s]
}

// fwRule is an enabled inbound firewall rule for CLIProxyAPI's program.
type fwRule struct {
	Action    string // Allow or Block
	Profile   string // e.g. "Private, Public", or "Any"
	Protocol  string // TCP, UDP or Any
	LocalPort string // "Any", or a comma-separated list
}

// fwReport is what the check found: the category of the network the phone address is on
// (Private, Public or DomainAuthenticated) and the rules for CLIProxyAPI's program.
type fwReport struct {
	Category string
	Port     int
	Rules    []fwRule
}

var errFirewallUnsupported = errors.New("not on Windows")

// Replaced in tests.
var (
	checkFirewallFn = checkFirewall
	allowFirewallFn = allowFirewall
)

// firewallVerdict works out whether phones on the network can reach the port. A block rule
// wins over any allow rule, as it does in Windows Firewall.
func firewallVerdict(r fwReport) fwState {
	if r.Category == "" {
		return fwUnknown
	}
	profile := r.Category
	if profile == "DomainAuthenticated" {
		profile = "Domain"
	}
	applies := func(rule fwRule) bool {
		if !strings.Contains(rule.Profile, profile) && !strings.EqualFold(rule.Profile, "Any") {
			return false
		}
		if !strings.EqualFold(rule.Protocol, "TCP") && !strings.EqualFold(rule.Protocol, "Any") {
			return false
		}
		if rule.LocalPort == "" || strings.EqualFold(rule.LocalPort, "Any") || r.Port == 0 {
			return true
		}
		for _, p := range strings.Split(rule.LocalPort, ",") {
			if strings.TrimSpace(p) == strconv.Itoa(r.Port) {
				return true
			}
		}
		return false
	}
	state := fwMissing
	for _, rule := range r.Rules {
		if !applies(rule) {
			continue
		}
		switch {
		case strings.EqualFold(rule.Action, "Block"):
			return fwBlocked
		case strings.EqualFold(rule.Action, "Allow"):
			state = fwAllowed
		}
	}
	return state
}

// firewallCache keeps the last check, since one takes a couple of seconds.
type firewallCache struct {
	mu       sync.Mutex
	state    fwState
	ip       string
	port     int
	at       time.Time
	checking bool
	asking   bool   // the administrator prompt is open
	result   string // why the last request to allow failed, if it did
}

var firewall = &firewallCache{}

const firewallRecheck = 2 * time.Minute

// status returns the last known state for the phone address and port, and starts a check in
// the background when it is missing or old.
func (f *firewallCache) status(ip string, port int) (state fwState, asking bool, result string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ip != ip || f.port != port {
		f.ip, f.port, f.state, f.at, f.result = ip, port, fwUnknown, time.Time{}, ""
	}
	if !f.checking && !f.asking && time.Since(f.at) > firewallRecheck {
		f.checking = true
		go f.check(ip, port)
	}
	return f.state, f.asking, f.result
}

func (f *firewallCache) check(ip string, port int) {
	report, err := checkFirewallFn(ip)
	report.Port = port
	state := fwUnknown
	if err == nil {
		state = firewallVerdict(report)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checking = false
	if f.ip == ip && f.port == port {
		f.state, f.at = state, time.Now()
	}
}

// requestAllow asks Windows to allow the phone port, unless it is already asking. It returns
// the notice the status page shows.
func (f *firewallCache) requestAllow(ip string, port int) string {
	f.mu.Lock()
	if f.asking {
		f.mu.Unlock()
		return "Windows is already asking for permission on this PC."
	}
	f.asking, f.result = true, ""
	f.mu.Unlock()
	go func() {
		err := allowFirewallFn(port)
		report, checkErr := checkFirewallFn(ip)
		report.Port = port
		f.mu.Lock()
		defer f.mu.Unlock()
		f.asking = false
		if checkErr == nil {
			f.state, f.at = firewallVerdict(report), time.Now()
		}
		if err != nil || f.state != fwAllowed {
			f.result = "Windows did not make the change. If you clicked No, try again and click Yes."
			hostLog("warn", pluginName+": allowing the phone page in Windows Firewall failed", map[string]any{"error": fmt.Sprint(err), "state": f.state.String()})
		}
	}()
	return "Windows asks for permission on this PC. Click Yes to let your phone connect."
}

// asking reports whether the administrator prompt is open, so the status page updates sooner.
func (f *firewallCache) isAsking() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asking
}

// firewallRuleName names the rule the plugin adds, so asking again replaces it.
const firewallRuleName = "Use It or Lose It phone page"

// renderFirewallHint writes the firewall part of the phone section, if there is one to show.
func renderFirewallHint(b *bytes.Buffer, ip string, port int) {
	state, asking, result := firewall.status(ip, port)
	var msg, tone string
	switch {
	case asking:
		b.WriteString(`<p class="notice fw">Waiting for your answer to the Windows permission prompt on this PC.</p>`)
		return
	case state == fwBlocked:
		msg, tone = "Windows Firewall blocks the phone page, so your phone can't connect yet.", "bad"
	case state == fwMissing:
		msg, tone = "Windows Firewall may stop your phone from connecting. If Windows asked whether CLIProxyAPI may use the network, choose Allow, or use this button.", "fw-warn"
	default:
		return
	}
	if result != "" {
		msg += " " + result
	}
	fmt.Fprintf(b, `<div class="notice %s fw">%s<span>%s <span class="fw-actions"><a class="btn allow-firewall" href="status?action=allow-firewall">Allow in Windows Firewall</a><span class="meta">Windows asks for permission. Only devices on your local network can then reach port %d.</span></span></span></div>`,
		tone, alertIcon, html.EscapeString(msg), port)
}

const firewallCSS = `
.notice.fw{margin:0 0 12px}
.notice.fw-warn{background:var(--tint-warn);border-color:var(--tint-warn-line)}
.notice.fw-warn .ic{color:var(--icon-warn)}
.fw-actions{display:flex;flex-wrap:wrap;align-items:center;gap:6px 12px;margin-top:10px}
.fw-actions .meta{flex:1 1 200px}
`
