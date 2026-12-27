package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The cost view answers "what would these requests have cost on the Claude API?". Every
// served request reports its token counts; they are added up per account, model and hour,
// and priced with Anthropic's published API rates when the page is drawn.

const (
	costFile      = "api-cost.json"
	costBucket    = time.Hour
	costRetention = 31 * 24 * time.Hour // the longest period shown, plus a day
)

// costPeriods are the periods the page offers, in the order of its switch.
var costPeriods = []struct {
	Key   string
	Label string
	Span  time.Duration
}{
	{"7d", "Last 7 days", 7 * 24 * time.Hour},
	{"30d", "Last 30 days", 30 * 24 * time.Hour},
}

// apiRate is one price card, in US dollars per million tokens.
type apiRate struct {
	Input, Output, CacheWrite5m, CacheWrite1h, CacheRead float64
}

// apiPrice is a model's pricing. A request whose prompt (input plus cache reads and writes)
// exceeds LongOver tokens pays the Long card for all of its tokens.
type apiPrice struct {
	Name     string
	Base     apiRate
	LongOver int64
	Long     apiRate
}

// apiPrices are the Claude API list prices from platform.claude.com/docs/en/about-claude/pricing,
// checked 2026-12-23. Claude 4.6 and later (except Haiku 5.5) have no long-context premium.
var apiPrices = map[string]apiPrice{
	"claude-fable-5-2":  {Name: "Fable 5.2", Base: apiRate{8, 40, 10, 16, 0.20}},
	"claude-mythos-5-2": {Name: "Mythos 5.2", Base: apiRate{8, 40, 10, 16, 0.20}},
	"claude-fable-5-1":  {Name: "Fable 5.1", Base: apiRate{10, 50, 12.50, 20, 0.25}},
	"claude-mythos-5-1": {Name: "Mythos 5.1", Base: apiRate{10, 50, 12.50, 20, 0.25}},
	"claude-fable-5":    {Name: "Fable 5", Base: apiRate{10, 50, 12.50, 20, 1}},
	"claude-mythos-5":   {Name: "Mythos 5", Base: apiRate{10, 50, 12.50, 20, 1}},
	"claude-opus-5-6":   {Name: "Opus 5.6", Base: apiRate{4, 20, 5, 8, 0.20}},
	"claude-opus-5-5":   {Name: "Opus 5.5", Base: apiRate{4, 20, 5, 8, 0.20}},
	"claude-opus-5":     {Name: "Opus 5", Base: apiRate{5, 25, 6.25, 10, 0.50}},
	"claude-opus-4-8":   {Name: "Opus 4.8", Base: apiRate{5, 25, 6.25, 10, 0.50}},
	"claude-opus-4-7":   {Name: "Opus 4.7", Base: apiRate{5, 25, 6.25, 10, 0.50}},
	"claude-opus-4-6":   {Name: "Opus 4.6", Base: apiRate{5, 25, 6.25, 10, 0.50}},
	"claude-opus-4-5":   {Name: "Opus 4.5", Base: apiRate{5, 25, 6.25, 10, 0.50}},
	"claude-opus-4-1":   {Name: "Opus 4.1", Base: apiRate{15, 75, 18.75, 30, 1.50}},
	"claude-opus-4":     {Name: "Opus 4", Base: apiRate{15, 75, 18.75, 30, 1.50}},
	"claude-sonnet-5-6": {Name: "Sonnet 5.6", Base: apiRate{2, 10, 2.50, 4, 0.10}},
	"claude-sonnet-5-5": {Name: "Sonnet 5.5", Base: apiRate{2, 10, 2.50, 4, 0.10}},
	"claude-sonnet-5":   {Name: "Sonnet 5", Base: apiRate{2, 10, 2.50, 4, 0.20}},
	"claude-sonnet-4-6": {Name: "Sonnet 4.6", Base: apiRate{3, 15, 3.75, 6, 0.30}},
	"claude-sonnet-4-5": {Name: "Sonnet 4.5", Base: apiRate{3, 15, 3.75, 6, 0.30}},
	"claude-sonnet-4":   {Name: "Sonnet 4", Base: apiRate{3, 15, 3.75, 6, 0.30}},
	"claude-haiku-5-5": {Name: "Haiku 5.5", Base: apiRate{0.10, 0.50, 0.125, 0.20, 0.01},
		LongOver: 100_000, Long: apiRate{0.50, 2.50, 0.625, 1, 0.05}},
	"claude-haiku-4-5": {Name: "Haiku 4.5", Base: apiRate{1, 5, 1.25, 2, 0.10}},
}

// modelAliases are older short names that mean a listed model.
var modelAliases = map[string]string{
	"claude-opus-4-0":   "claude-opus-4",
	"claude-sonnet-4-0": "claude-sonnet-4",
}

var (
	dateSuffix    = regexp.MustCompile(`[-@]\d{8}$`)
	bracketSuffix = regexp.MustCompile(`\[[^\]]*\]$`)
)

// normalizeModel turns the model name a request reports into the key of apiPrices:
// "claude-opus-4-5-20251101", "anthropic.claude-opus-4-5@20251101" and
// "claude-opus-4-8[1m]" all become their bare model ID.
func normalizeModel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	m = strings.TrimPrefix(m, "anthropic.")
	m = bracketSuffix.ReplaceAllString(m, "")
	m = strings.TrimSuffix(m, "-thinking")
	m = dateSuffix.ReplaceAllString(m, "")
	m = strings.TrimSuffix(m, "-v1:0")
	if a, ok := modelAliases[m]; ok {
		m = a
	}
	return m
}

// tokenTally is what a group of requests used. Input excludes cache reads and writes, and
// output includes thinking, as the Claude API reports them.
type tokenTally struct {
	Requests     int64 `json:"n"`
	Input        int64 `json:"i,omitempty"`
	Output       int64 `json:"o,omitempty"`
	CacheRead    int64 `json:"r,omitempty"`
	CacheWrite   int64 `json:"w,omitempty"`
	CacheWrite1h int64 `json:"w1,omitempty"` // the part of CacheWrite in the 1-hour cache, as far as known
}

func (t *tokenTally) add(o tokenTally) {
	t.Requests += o.Requests
	t.Input += o.Input
	t.Output += o.Output
	t.CacheRead += o.CacheRead
	t.CacheWrite += o.CacheWrite
	t.CacheWrite1h += o.CacheWrite1h
}

// atLeast raises each count to o's. Of two tallies where one grew out of the other, that
// leaves the later one.
func (t *tokenTally) atLeast(o tokenTally) {
	t.Requests = max(t.Requests, o.Requests)
	t.Input = max(t.Input, o.Input)
	t.Output = max(t.Output, o.Output)
	t.CacheRead = max(t.CacheRead, o.CacheRead)
	t.CacheWrite = max(t.CacheWrite, o.CacheWrite)
	t.CacheWrite1h = max(t.CacheWrite1h, o.CacheWrite1h)
}

func (t tokenTally) tokens() int64 { return t.Input + t.Output + t.CacheRead + t.CacheWrite }

// costLine is the tally of one account, model and hour, as stored.
type costLine struct {
	Hour  int64  `json:"h"`           // start of the hour, Unix seconds
	Model string `json:"m"`           // normalized model name
	Long  bool   `json:"l,omitempty"` // priced on the model's long-prompt card
	tokenTally
}

type costKey struct {
	Hour  int64
	Model string
	Long  bool
}

type costFileData struct {
	Version  int                   `json:"version"`
	Since    int64                 `json:"since"` // when counting started, Unix seconds
	Accounts map[string][]costLine `json:"accounts"`
}

// costStore keeps the token tallies, keyed like the history by account label.
type costStore struct {
	mu      sync.Mutex
	saveMu  sync.Mutex
	path    string
	loaded  bool
	pending bool // the file exists but could not be read; it must be merged before writing
	// overlaps is set once the folder changes: the next file may be one these tallies came from
	// or went to, so the same hour is not added twice.
	overlaps bool
	dirty    bool
	since    time.Time
	accounts map[string]map[costKey]*tokenTally
}

var costs = &costStore{accounts: map[string]map[costKey]*tokenTally{}}

func (c pluginConfig) costPath() string {
	return filepath.Join(filepath.Dir(c.historyPath()), costFile)
}

// recordCost adds a served request to the tallies. It is called for every usage record, so
// it only does map updates.
func recordCost(rec hostUsageRecord, at time.Time) {
	d := rec.Detail
	t := tokenTally{Requests: 1, Input: max(d.InputTokens, 0), Output: max(d.OutputTokens, 0),
		CacheRead: max(d.CacheReadTokens, 0), CacheWrite: max(d.CacheCreationTokens, 0)}
	t.CacheWrite1h = min(max(d.CacheCreation1hTokens, 0), t.CacheWrite)
	if t.tokens() == 0 {
		return
	}
	model := normalizeModel(firstNonEmpty(rec.ResponseModel, rec.Model))
	if model == "" {
		model = "unknown"
	}
	long := false
	if p, ok := apiPrices[model]; ok && p.LongOver > 0 {
		long = t.Input+t.CacheRead+t.CacheWrite > p.LongOver
	}
	costs.add(accountKey(rec.AuthID), costKey{Hour: at.Truncate(costBucket).Unix(), Model: model, Long: long}, t, at)
}

// accountKey is the history key of the account with this credential ID, or the ID itself
// for an account the refresh has not listed yet.
func accountKey(authID string) string {
	state.mu.RLock()
	acc, ok := state.accounts[authID]
	state.mu.RUnlock()
	if !ok {
		return strings.ToLower(authID)
	}
	return historyKey(acc)
}

func (s *costStore) add(account string, key costKey, t tokenTally, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.since.IsZero() {
		s.since = now
	}
	lines := s.accounts[account]
	if lines == nil {
		lines = map[costKey]*tokenTally{}
		s.accounts[account] = lines
	}
	if cur, ok := lines[key]; ok {
		cur.add(t)
	} else {
		lines[key] = &t
		s.prune(now)
	}
	s.dirty = true
}

// rename moves an account's tallies to another key, adding them to any already there. A
// request served before the first listing after a start is counted under its credential ID
// (accountKey); once the account is listed, its tallies join the ones under its label.
func (s *costStore) rename(from, to string) {
	if from == to {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.accounts[from]
	if src == nil {
		return
	}
	dst := s.accounts[to]
	if dst == nil {
		dst = map[costKey]*tokenTally{}
		s.accounts[to] = dst
	}
	for k, t := range src {
		if cur, ok := dst[k]; ok {
			cur.add(*t)
		} else {
			dst[k] = t
		}
	}
	delete(s.accounts, from)
	s.dirty = true
}

func (s *costStore) prune(now time.Time) {
	cutoff := now.Add(-costRetention).Unix()
	for account, lines := range s.accounts {
		for k := range lines {
			if k.Hour < cutoff {
				delete(lines, k)
			}
		}
		if len(lines) == 0 {
			delete(s.accounts, account)
		}
	}
	if !s.since.IsZero() && s.since.Unix() < cutoff {
		// Older tallies are gone, so the figures now cover the whole retention period.
		s.since = time.Unix(cutoff, 0)
	}
}

func (s *costStore) isLoaded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loaded
}

// load switches to the file at path, merging what is already counted in memory.
func (s *costStore) load(path string) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	// From the second folder on, the file may hold tallies that are already in memory.
	s.mu.Lock()
	s.overlaps = s.overlaps || (s.loaded && !s.pending)
	s.mu.Unlock()
	s.loadFile(path)
}

func (s *costStore) loadFile(path string) {
	raw, errRead := os.ReadFile(path)
	var data costFileData
	var errDecode error
	if errRead == nil {
		if errDecode = json.Unmarshal(raw, &data); errDecode != nil {
			if errRename := os.Rename(path, path+".bad"); errRename != nil {
				errRead = errRename // leave it alone rather than overwrite it
			}
		}
	}
	s.mu.Lock()
	s.path, s.loaded = path, true
	s.pending = errRead != nil && !errors.Is(errRead, fs.ErrNotExist)
	hadTallies := len(s.accounts) > 0
	if errRead == nil && errDecode == nil {
		for account, list := range data.Accounts {
			lines := s.accounts[account]
			if lines == nil {
				lines = map[costKey]*tokenTally{}
				s.accounts[account] = lines
			}
			for _, l := range list {
				k := costKey{Hour: l.Hour, Model: l.Model, Long: l.Long}
				if cur, ok := lines[k]; ok && s.overlaps {
					cur.atLeast(l.tokenTally)
				} else if ok {
					cur.add(l.tokenTally)
				} else {
					t := l.tokenTally
					lines[k] = &t
				}
			}
		}
		if data.Since > 0 && (s.since.IsZero() || data.Since < s.since.Unix()) {
			s.since = time.Unix(data.Since, 0)
		}
		s.prune(time.Now())
	}
	s.dirty = s.dirty || hadTallies
	s.mu.Unlock()
	switch {
	case errRead != nil && !errors.Is(errRead, fs.ErrNotExist):
		hostLog("warn", pluginName+": reading API cost tallies failed, they are left as they are", map[string]any{"path": path, "error": errRead.Error()})
	case errDecode != nil:
		hostLog("warn", pluginName+": API cost tallies are unreadable, moved them to .bad and starting fresh", map[string]any{"path": path, "error": errDecode.Error()})
	}
}

// save writes the tallies if they changed.
func (s *costStore) save() {
	if superseded() {
		return // the newer copy owns the file
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	pending, path := s.pending, s.path
	s.mu.Unlock()
	if pending {
		s.loadFile(path)
		s.mu.Lock()
		pending = s.pending
		s.mu.Unlock()
		if pending {
			return
		}
	}
	s.mu.Lock()
	if !s.dirty || s.path == "" {
		s.mu.Unlock()
		return
	}
	data := costFileData{Version: 1, Accounts: map[string][]costLine{}}
	if !s.since.IsZero() {
		data.Since = s.since.Unix()
	}
	for account, lines := range s.accounts {
		list := make([]costLine, 0, len(lines))
		for k, t := range lines {
			list = append(list, costLine{Hour: k.Hour, Model: k.Model, Long: k.Long, tokenTally: *t})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Hour != list[j].Hour {
				return list[i].Hour < list[j].Hour
			}
			if list[i].Model != list[j].Model {
				return list[i].Model < list[j].Model
			}
			return !list[i].Long && list[j].Long
		})
		data.Accounts[account] = list
	}
	raw, err := json.Marshal(data)
	path = s.path
	s.dirty = false
	s.mu.Unlock()
	if err == nil {
		err = writeFileAtomic(path, raw)
	}
	if err != nil {
		s.mu.Lock()
		s.dirty = true
		s.mu.Unlock()
		hostLog("warn", pluginName+": saving API cost tallies failed", map[string]any{"path": path, "error": err.Error()})
	}
}

// costBreakdown is the API price of some usage, split by what was paid for.
type costBreakdown struct {
	Input, Output, CacheWrite, CacheRead float64
}

func (c *costBreakdown) add(o costBreakdown) {
	c.Input += o.Input
	c.Output += o.Output
	c.CacheWrite += o.CacheWrite
	c.CacheRead += o.CacheRead
}

func (c costBreakdown) total() float64 { return c.Input + c.Output + c.CacheWrite + c.CacheRead }

// priceTally prices usage of one model. Cache writes not known to be for the 1-hour cache are
// priced at the 5-minute rate, since older proxies do not report the duration.
func priceTally(model string, long bool, t tokenTally) (costBreakdown, bool) {
	p, ok := apiPrices[model]
	if !ok {
		return costBreakdown{}, false
	}
	r := p.Base
	if long && p.LongOver > 0 {
		r = p.Long
	}
	const perM = 1e6
	return costBreakdown{
		Input:      float64(t.Input) * r.Input / perM,
		Output:     float64(t.Output) * r.Output / perM,
		CacheWrite: (float64(t.CacheWrite-t.CacheWrite1h)*r.CacheWrite5m + float64(t.CacheWrite1h)*r.CacheWrite1h) / perM,
		CacheRead:  float64(t.CacheRead) * r.CacheRead / perM,
	}, true
}

// modelCost is one model's share of a cost summary.
type modelCost struct {
	Model  string // normalized name
	Name   string // display name; the raw name for an unpriced model
	Priced bool
	Tokens tokenTally
	Cost   costBreakdown
}

// accountCost is one account's usage over a period.
type accountCost struct {
	Account string
	Tokens  tokenTally
	Cost    costBreakdown
	Models  []modelCost
}

// costSummary is the usage of every account over one period.
type costSummary struct {
	From, To time.Time
	Since    time.Time // when counting started, if inside the period
	Tokens   tokenTally
	Cost     costBreakdown
	Cache    cacheStats
	Unpriced tokenTally // usage of models without a known price
	Accounts []accountCost
	Models   []modelCost
}

// summarize adds up the tallies from now-span to now. Accounts and models are sorted by
// cost, highest first.
func (s *costStore) summarize(now time.Time, span time.Duration) costSummary {
	from := now.Add(-span)
	sum := costSummary{From: from, To: now}
	// The first hour is only partly inside; it is counted whole rather than dropped.
	fromHour := from.Truncate(costBucket).Unix()
	totals := map[string]*modelCost{}
	s.mu.Lock()
	if s.since.After(from) {
		sum.Since = s.since
	}
	for account, lines := range s.accounts {
		ac := accountCost{Account: account}
		models := map[string]*modelCost{}
		for k, t := range lines {
			if k.Hour < fromHour || k.Hour > now.Unix() {
				continue
			}
			cost, priced := priceTally(k.Model, k.Long, *t)
			for _, m := range []map[string]*modelCost{models, totals} {
				mc := m[k.Model]
				if mc == nil {
					mc = &modelCost{Model: k.Model, Name: k.Model, Priced: priced}
					if p, ok := apiPrices[k.Model]; ok {
						mc.Name = p.Name
					}
					m[k.Model] = mc
				}
				mc.Tokens.add(*t)
				mc.Cost.add(cost)
			}
			ac.Tokens.add(*t)
			ac.Cost.add(cost)
			sum.Cache.add(cacheTally(k.Model, k.Long, *t))
			if !priced {
				sum.Unpriced.add(*t)
			}
		}
		if ac.Tokens.Requests == 0 {
			continue
		}
		ac.Models = sortedModels(models)
		sum.Accounts = append(sum.Accounts, ac)
		sum.Tokens.add(ac.Tokens)
		sum.Cost.add(ac.Cost)
	}
	s.mu.Unlock()
	sort.Slice(sum.Accounts, func(i, j int) bool {
		a, b := sum.Accounts[i], sum.Accounts[j]
		if a.Cost.total() != b.Cost.total() {
			return a.Cost.total() > b.Cost.total()
		}
		return a.Account < b.Account
	})
	sum.Models = sortedModels(totals)
	return sum
}

func sortedModels(m map[string]*modelCost) []modelCost {
	out := make([]modelCost, 0, len(m))
	for _, mc := range m {
		out = append(out, *mc)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost.total() != out[j].Cost.total() {
			return out[i].Cost.total() > out[j].Cost.total()
		}
		if out[i].Tokens.tokens() != out[j].Tokens.tokens() {
			return out[i].Tokens.tokens() > out[j].Tokens.tokens()
		}
		return out[i].Model < out[j].Model
	})
	return out
}
