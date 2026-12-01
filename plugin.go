package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"gopkg.in/yaml.v3"
)

const (
	pluginName    = "claude-use-it-or-lose-it"
	pluginTitle   = "Use It or Lose It"
	pluginVersion = "1.4.0"
	resourcePath  = "/status"
	// dataPath is the management route that serves the page with account data. Unlike the
	// resource address, which anyone who can reach the proxy may open, it needs the
	// management key.
	dataPath        = "/v0/management/" + pluginName + "/status"
	claudeProvider  = "claude"
	defaultInterval = 30
	minInterval     = 5
)

// Config keys double as the labels the management panel shows (it has no separate label
// field), so they are written as plain sentence-case text. The legacy snake_case keys are
// still accepted so older config.yaml files keep working. The former "Weekly limit to order by"
// (weekly_window) setting is ignored: Claude plans no longer have separate Opus or Sonnet
// weekly limits, so accounts are always ordered by the all-models weekly limit.
const (
	keyInterval     = "Check usage every (minutes)"
	keyDeprioritize = "Move full accounts to the bottom"
	keyShadow       = "Watch only, do not change routing"
	keyHistoryDir   = "Folder for usage history"
	keyPhone        = "Phone access on your network"
	keyPhonePort    = "Phone access port"
)

var legacyKeys = map[string]string{
	keyInterval:     "refresh_interval_minutes",
	keyDeprioritize: "deprioritize_exhausted",
}

// pluginConfig mirrors plugins.configs.claude-use-it-or-lose-it in config.yaml.
type pluginConfig struct {
	RefreshIntervalMinutes int
	DeprioritizeExhausted  *bool
	Shadow                 bool
	HistoryDir             string
	PhoneAccess            bool
	PhonePort              int
}

// parseConfig reads the plugin block, preferring the labelled keys over the legacy ones.
func parseConfig(data []byte) (pluginConfig, error) {
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return pluginConfig{}, err
	}
	get := func(key string) (any, bool) {
		if v, ok := raw[key]; ok && v != nil {
			return v, true
		}
		v, ok := raw[legacyKeys[key]]
		return v, ok && v != nil
	}
	cfg := pluginConfig{}
	if v, ok := get(keyInterval); ok {
		cfg.RefreshIntervalMinutes = parseInt(v)
	}
	if v, ok := get(keyDeprioritize); ok {
		if b, ok := parseBool(v); ok {
			cfg.DeprioritizeExhausted = &b
		}
	}
	if v, ok := raw[keyShadow]; ok && v != nil {
		cfg.Shadow, _ = parseBool(v)
	}
	if v, ok := raw[keyHistoryDir]; ok && v != nil {
		cfg.HistoryDir = strings.TrimSpace(fmt.Sprint(v))
	}
	if v, ok := raw[keyPhone]; ok && v != nil {
		cfg.PhoneAccess, _ = parseBool(v)
	}
	if v, ok := raw[keyPhonePort]; ok && v != nil {
		cfg.PhonePort = parseInt(v)
	}
	return cfg, nil
}

// parseInt reads a whole number written as a YAML number or a string. Anything else is 0, which
// means the default.
func parseInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(strings.TrimSpace(n))
		return i
	}
	return 0
}

// parseBool reads an on/off value the way people write it in YAML or the panel: true/false,
// yes/no, on/off or 1/0. ok is false for anything else, so the caller keeps its default.
func parseBool(v any) (value, ok bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case int:
		return x != 0, x == 0 || x == 1
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true", "yes", "on", "1":
			return true, true
		case "false", "no", "off", "0":
			return false, true
		}
	}
	return false, false
}

func (c pluginConfig) interval() time.Duration {
	m := c.RefreshIntervalMinutes
	if m <= 0 {
		m = defaultInterval
	}
	if m < minInterval {
		m = minInterval
	}
	return time.Duration(m) * time.Minute
}

func (c pluginConfig) deprioritizeExhausted() bool {
	return c.DeprioritizeExhausted == nil || *c.DeprioritizeExhausted
}

var currentConfig atomic.Value // pluginConfig

func loadedConfig() pluginConfig {
	if cfg, ok := currentConfig.Load().(pluginConfig); ok {
		return cfg
	}
	return pluginConfig{}
}

func configure(raw []byte) error {
	var req struct {
		ConfigYAML []byte `json:"config_yaml"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
	}
	cfg := pluginConfig{}
	if len(req.ConfigYAML) > 0 {
		parsed, err := parseConfig(req.ConfigYAML)
		if err != nil {
			return fmt.Errorf("decode plugin config: %w", err)
		}
		cfg = parsed
	}
	previous, reconfigured := currentConfig.Load().(pluginConfig)
	currentConfig.Store(cfg)
	if !reconfigured || previous.HistoryDir != cfg.HistoryDir {
		claimInstance(cfg.historyPath())
	}
	if previous.HistoryDir != cfg.HistoryDir || !history.loaded() {
		history.load(cfg.historyPath())
	}
	if previous.HistoryDir != cfg.HistoryDir || !costs.isLoaded() {
		costs.load(cfg.costPath())
	}
	// On first registration the refresher has not started yet; it runs its first check by
	// itself once the host has loaded the credentials.
	if reconfigured && previous.interval() != cfg.interval() {
		requestRefresh(true)
	}
	syncPhoneServer(cfg)
	return nil
}

func handleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		if err := configure(request); err != nil {
			return nil, err
		}
		startRefresher()
		return okEnvelope(registration())
	case pluginabi.MethodSchedulerPick:
		return pick(request)
	case pluginabi.MethodUsageHandle:
		handleUsage(request)
		return okEnvelope(map[string]any{})
	case pluginabi.MethodManagementRegister:
		return okEnvelope(map[string]any{
			"routes": []map[string]string{{
				"Method":      http.MethodGet,
				"Path":        dataPath,
				"Description": "The status page with account data.",
			}},
			"resources": []map[string]string{{
				"Path":        resourcePath,
				"Menu":        pluginTitle,
				"Description": "Claude accounts ordered by weekly reset, soonest first, with usage history.",
			}},
		})
	case pluginabi.MethodManagementHandle:
		return handleResource(request)
	default:
		return errorEnvelope("unknown_method", "unknown method: "+method), nil
	}
}

func registration() map[string]any {
	return map[string]any{
		"schema_version": pluginabi.SchemaVersion,
		"metadata": pluginapi.Metadata{
			Name:             pluginName,
			Version:          pluginVersion,
			Author:           "Akhila Abesinghe",
			GitHubRepository: "https://github.com/akhilasuraj/claude-use-it-or-lose-it",
			Logo:             pluginLogo,
			// The host HTML-escapes descriptions and the panel shows them as plain text, so keep
			// them free of ' " & < > (TestConfigFieldDescriptionsArePlain guards this).
			ConfigFields: []pluginapi.ConfigField{
				{
					Name:        keyInterval,
					Type:        pluginapi.ConfigFieldTypeInteger,
					Default:     defaultInterval,
					Description: "How often the plugin checks account usage with Anthropic. Minimum 5, default 30. Requests never trigger a check.",
				},
				{
					Name:        keyDeprioritize,
					Type:        pluginapi.ConfigFieldTypeBoolean,
					Default:     true,
					Description: "Accounts at 100 percent of their weekly or 5-hour limit are tried last. Default on.",
				},
				{
					Name:        keyShadow,
					Type:        pluginapi.ConfigFieldTypeBoolean,
					Default:     false,
					Description: "The status page shows which account the plugin would pick, but requests keep using the normal routing. Use it to compare before switching over.",
				},
				{
					Name:        keyHistoryDir,
					Type:        pluginapi.ConfigFieldTypeString,
					Default:     "",
					Description: "Where the usage history file is kept. Leave empty to use your user config folder. In Docker, point it at a mounted volume.",
				},
				{
					Name:        keyPhone,
					Type:        pluginapi.ConfigFieldTypeBoolean,
					Default:     false,
					Description: "Serves a read-only stats page for phones on the same network as this PC, on its own port. The status page then shows a QR code to open it. Default off.",
				},
				{
					Name:        keyPhonePort,
					Type:        pluginapi.ConfigFieldTypeInteger,
					Default:     defaultPhonePort,
					Description: "The port of the phone page. Default 8318. The PC firewall must allow it on private networks.",
				},
			},
		},
		"capabilities": map[string]any{
			"scheduler":                   true,
			"scheduler_across_priorities": true,
			"management_api":              true,
			"usage_plugin":                true,
		},
	}
}

// ---- scheduling --------------------------------------------------------------------------

type pickStats struct {
	mu     sync.Mutex
	counts map[string]int64 // picks the plugin made, or would have made in watch-only mode
	served map[string]int64 // requests that were actually sent with each account
	lastID string
	lastAt time.Time
}

var stats = &pickStats{counts: map[string]int64{}, served: map[string]int64{}}

func (s *pickStats) recordServed(id string) {
	if id == "" {
		return
	}
	s.mu.Lock()
	s.served[id]++
	s.mu.Unlock()
}

func (s *pickStats) record(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counts[id]++
	s.lastID = id
	s.lastAt = time.Now()
}

func pick(raw []byte) ([]byte, error) {
	var req pluginapi.SchedulerPickRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	cfg := loadedConfig()
	markOffered(req.Candidates)
	id := decide(req.Candidates, snapshotAccounts(), cfg, state.checkedAll.Load(), time.Now()).chosenID()
	if id == "" {
		// Leave the decision to the configured built-in routing strategy.
		return okEnvelope(pluginapi.SchedulerPickResponse{Handled: false})
	}
	stats.record(id)
	if cfg.Shadow {
		// Watch-only mode: count the choice but let the built-in strategy decide.
		return okEnvelope(pluginapi.SchedulerPickResponse{Handled: false})
	}
	return okEnvelope(pluginapi.SchedulerPickResponse{AuthID: id, Handled: true})
}

// waitReason says why the plugin leaves a pick to the normal routing.
type waitReason int

const (
	notWaiting        waitReason = iota // an account was chosen
	waitNoAccounts                      // there are no candidates
	waitOtherProvider                   // another provider could serve this request
	waitFirstCheck                      // no refresh has checked every account yet
	waitAllPaused                       // the proxy is holding every account back
	waitLoginExpired                    // every account that could be used needs a new login
	waitNoData                          // the account that would come first has no reset data
)

// decision is the plugin's routing decision: the order it ranks the accounts in, the account
// it picks, the one that takes over after that, and why it picks none. pick and the status
// page both read it, so the page shows what routing does.
type decision struct {
	order  []rankedCandidate // best first
	chosen int               // index in order, or -1 when the normal routing decides
	next   int               // index in order of the account that takes over, or -1
	wait   waitReason        // why chosen is -1
}

func (d decision) chosenID() string {
	if d.chosen < 0 {
		return ""
	}
	return d.order[d.chosen].id
}

// decide makes the routing decision for these candidates from cached data only; it never
// performs network calls. checkedAll says whether a refresh has checked every account yet:
// until then the readings cover only some accounts, and ordering by them would favour
// whichever were checked first. An account the proxy is holding back (Unavailable) is ranked
// after every account that can take requests and is never chosen. The proxy does not offer
// such accounts to pick, so this matters for the page, which ranks every enabled account: it
// lists them in the order requests actually go, and a paused account moves back up by itself
// when the proxy offers it again.
func decide(cands []pluginapi.SchedulerAuthCandidate, accounts map[string]accountState, cfg pluginConfig, checkedAll bool, now time.Time) decision {
	d := decision{chosen: -1, next: -1}
	if len(cands) == 0 {
		d.wait = waitNoAccounts
		return d
	}
	for _, c := range cands {
		if !isClaude(c.Provider) {
			d.wait = waitOtherProvider
			return d
		}
	}
	d.order = rankCandidates(cands, accounts, cfg, now)
	if !checkedAll {
		d.wait = waitFirstCheck
		return d
	}
	first, next := -1, -1
	for i, rc := range d.order {
		if accounts[rc.id].paused(now) {
			continue
		}
		if first < 0 {
			first = i
			continue
		}
		next = i
		break
	}
	switch {
	case first < 0:
		d.wait = waitAllPaused
	case d.order[first].expired:
		// Expired logins are ranked last, so every account that could be used has one.
		d.wait = waitLoginExpired
	case !d.order[first].hasReset:
		d.wait = waitNoData
	default:
		d.chosen, d.next = first, next
	}
	return d
}

type rankedCandidate struct {
	id        string
	priority  int
	hasReset  bool
	resetsAt  time.Time
	exhausted bool
	expired   bool // its login has expired, so it cannot serve requests
	paused    bool // the proxy is holding it back after a rate limit, so it is not offered
}

func rankCandidates(cands []pluginapi.SchedulerAuthCandidate, accounts map[string]accountState, cfg pluginConfig, now time.Time) []rankedCandidate {
	out := make([]rankedCandidate, 0, len(cands))
	for _, c := range cands {
		rc := rankedCandidate{id: c.ID, priority: c.Priority}
		acc, ok := accounts[c.ID]
		rc.expired = ok && acc.LoginExpired
		rc.paused = ok && acc.paused(now)
		// Readings stay usable after a failed check; only an expired login makes them meaningless.
		if ok && !acc.LoginExpired {
			if w, ok := acc.Windows[allModelsWindow]; ok && w.ResetsAt.After(now) {
				rc.hasReset = true
				rc.resetsAt = w.ResetsAt
			}
			if cfg.deprioritizeExhausted() && acc.exhausted(now) {
				rc.exhausted = true
			}
		}
		out = append(out, rc)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.expired != b.expired {
			return !a.expired
		}
		if a.paused != b.paused {
			return !a.paused
		}
		if a.exhausted != b.exhausted {
			return !a.exhausted
		}
		if a.hasReset != b.hasReset {
			return a.hasReset
		}
		if a.hasReset && !a.resetsAt.Equal(b.resetsAt) {
			return a.resetsAt.Before(b.resetsAt)
		}
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		return a.id < b.id
	})
	return out
}

// ---- resource page -----------------------------------------------------------------------

type managementRequest struct {
	Method string
	Path   string
	Query  url.Values
}

type managementResponse struct {
	StatusCode int         `json:"StatusCode"`
	Headers    http.Header `json:"Headers"`
	Body       []byte      `json:"Body"`
}

func handleResource(raw []byte) ([]byte, error) {
	var req managementRequest
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, fmt.Errorf("decode resource request: %w", err)
		}
	}
	if req.Path != dataPath {
		// The resource address is not authenticated, so it serves only the page shell.
		return htmlResponse(renderShell())
	}
	notice := ""
	switch strings.ToLower(req.Query.Get("action")) {
	case "refresh":
		if requestRefresh(false) {
			notice = "Refresh started. This page reloads automatically."
		} else {
			notice = "A refresh is running or ran less than a minute ago, so this one was skipped."
		}
	case "new-phone-link":
		phoneTokens.replace(loadedConfig().phonePath())
		notice = "New phone link made. Phones need to scan the new QR code."
	case "allow-firewall":
		if addrs := lanAddresses(); len(addrs) > 0 {
			notice = firewall.requestAllow(addrs[0], loadedConfig().phonePort())
		}
	}
	return htmlResponse(renderPage(notice, time.Now()))
}

func htmlResponse(body []byte) ([]byte, error) {
	return okEnvelope(managementResponse{
		StatusCode: http.StatusOK,
		Headers: http.Header{
			"content-type":  []string{"text/html; charset=utf-8"},
			"cache-control": []string{"no-store"},
		},
		Body: body,
	})
}
