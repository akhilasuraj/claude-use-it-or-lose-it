package main

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Phone access: a read-only stats page for phones on the same network as the PC. The proxy's
// own routes are not used for it, because the proxy usually listens on 127.0.0.1 only and its
// plugin pages are not authenticated. Instead the plugin opens its own small web server on a
// separate port, off by default, that serves only this page. Its data needs a phone token: a
// random code that is not the management key, is shown only on the status page (as a QR code
// with the link), and is replaced with "New phone link".

const (
	defaultPhonePort = 8318
	phoneFile        = "phone.json"
)

func (c pluginConfig) phonePort() int {
	if c.PhonePort >= 1024 && c.PhonePort <= 65535 {
		return c.PhonePort
	}
	return defaultPhonePort
}

func (c pluginConfig) phonePath() string {
	return filepath.Join(filepath.Dir(c.historyPath()), phoneFile)
}

// ---- phone token -------------------------------------------------------------------------

type phoneStore struct {
	mu    sync.Mutex
	path  string
	token string
}

var phoneTokens = &phoneStore{}

// current returns the phone token kept at path, making one on first use.
func (s *phoneStore) current(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == path && s.token != "" {
		return s.token
	}
	s.path, s.token = path, ""
	if data, err := os.ReadFile(path); err == nil {
		var f struct {
			Token string `json:"token"`
		}
		if json.Unmarshal(data, &f) == nil && len(f.Token) >= 20 {
			s.token = f.Token
			return s.token
		}
	}
	s.token = s.makeLocked()
	return s.token
}

// replace makes a new token, so phones that have the old link can no longer open the stats.
func (s *phoneStore) replace(path string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.path = path
	s.token = s.makeLocked()
	return s.token
}

func (s *phoneStore) makeLocked() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	data, _ := json.Marshal(map[string]string{"token": token})
	err := os.MkdirAll(filepath.Dir(s.path), 0o700)
	if err == nil {
		err = writeFileAtomic(s.path, data)
	}
	if err != nil {
		// The token still works until the proxy restarts; then phones need the new link.
		hostLog("warn", pluginName+": could not save the phone link", map[string]any{"error": err.Error()})
	}
	return token
}

func (s *phoneStore) valid(path, presented string) bool {
	want := s.current(path)
	return presented != "" && subtle.ConstantTimeCompare([]byte(presented), []byte(want)) == 1
}

// ---- network addresses -------------------------------------------------------------------

type ifaceAddr struct {
	Name     string
	Up       bool
	Loopback bool
	IP       net.IP
}

// lanAddresses lists this PC's addresses on its local networks; tests replace it.
var lanAddresses = findLANAddresses

func findLANAddresses() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []ifaceAddr
	for _, ifc := range ifaces {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				out = append(out, ifaceAddr{Name: ifc.Name, Up: ifc.Flags&net.FlagUp != 0, Loopback: ifc.Flags&net.FlagLoopback != 0, IP: n.IP})
			}
		}
	}
	return pickLANAddresses(out)
}

// Adapters that are not the PC's own network connection: virtual switches, VMs, containers
// and VPNs. A phone on the Wi-Fi cannot reach their addresses.
var virtualAdapters = []string{"vethernet", "virtualbox", "vbox", "vmware", "hyper-v", "docker", "wsl", "tailscale", "zerotier", "vpn", "bluetooth", "loopback"}

// pickLANAddresses keeps private IPv4 addresses of real network adapters, home-network ranges
// first, since that is where a phone usually is.
func pickLANAddresses(addrs []ifaceAddr) []string {
	rank := func(ip net.IP) int {
		switch {
		case ip[0] == 192:
			return 0
		case ip[0] == 10:
			return 1
		default:
			return 2
		}
	}
	type found struct {
		ip   string
		rank int
	}
	var list []found
	seen := map[string]bool{}
next:
	for _, a := range addrs {
		ip := a.IP.To4()
		if !a.Up || a.Loopback || ip == nil || !ip.IsPrivate() {
			continue
		}
		name := strings.ToLower(a.Name)
		for _, v := range virtualAdapters {
			if strings.Contains(name, v) {
				continue next
			}
		}
		if s := ip.String(); !seen[s] {
			seen[s] = true
			list = append(list, found{s, rank(ip)})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].rank < list[j].rank })
	out := make([]string, len(list))
	for i, f := range list {
		out[i] = f.ip
	}
	return out
}

// ---- phone server ------------------------------------------------------------------------

type phoneServer struct {
	mu        sync.Mutex
	gen       int // bumped on every change, so an older run loop stops
	srv       *http.Server
	port      int
	listening bool
	err       string
}

type phoneStatus struct {
	listening bool
	port      int
	err       string
}

var (
	phoneSrv        = &phoneServer{}
	phoneCheckEvery = 5 * time.Second
)

func (p *phoneServer) status() phoneStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return phoneStatus{p.listening, p.port, p.err}
}

// syncPhoneServer starts, moves or stops the phone server to match the settings.
func syncPhoneServer(cfg pluginConfig) {
	p := phoneSrv
	p.mu.Lock()
	if cfg.PhoneAccess && p.gen > 0 && p.port == cfg.phonePort() && (p.listening || p.err != "") {
		p.mu.Unlock()
		return // already serving, or retrying, on this port
	}
	p.gen++
	gen := p.gen
	p.closeLocked()
	p.err = ""
	if !cfg.PhoneAccess {
		p.port = 0
		p.mu.Unlock()
		return
	}
	p.port = cfg.phonePort()
	p.mu.Unlock()
	go p.run(gen, cfg.phonePort())
}

func stopPhoneServer() {
	p := phoneSrv
	p.mu.Lock()
	p.gen++
	p.closeLocked()
	p.port, p.err = 0, ""
	p.mu.Unlock()
}

func (p *phoneServer) closeLocked() {
	if p.srv != nil {
		_ = p.srv.Close()
		p.srv = nil
	}
	p.listening = false
}

// run keeps the server up while this generation is current: it retries a port that is busy
// (for example while an older copy of the plugin still holds it) and closes the server once a
// newer copy of the plugin takes over.
func (p *phoneServer) run(gen, port int) {
	for {
		p.mu.Lock()
		if p.gen != gen {
			p.mu.Unlock()
			return
		}
		if superseded() {
			p.closeLocked()
			p.port, p.err = 0, ""
			p.mu.Unlock()
			return
		}
		if !p.listening {
			ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
			if err != nil {
				if p.err == "" {
					hostLog("warn", pluginName+": could not open the phone page port, retrying", map[string]any{"port": port, "error": err.Error()})
				}
				p.err = err.Error()
			} else {
				srv := &http.Server{Handler: phoneHandler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute}
				p.srv, p.listening, p.err = srv, true, ""
				go func() { _ = srv.Serve(ln) }()
				hostLog("info", pluginName+": phone page is on", map[string]any{"port": port})
			}
		}
		p.mu.Unlock()
		time.Sleep(phoneCheckEvery)
	}
}

// ---- phone handler -----------------------------------------------------------------------

const phoneCSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

func phoneHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", phoneCSP)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/":
			h.Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(renderPhoneShell())
		case "/data":
			token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !phoneTokens.valid(loadedConfig().phonePath(), strings.TrimSpace(token)) {
				http.Error(w, "this phone link is not valid", http.StatusUnauthorized)
				return
			}
			h.Set("Content-Type", "text/html; charset=utf-8")
			var b bytes.Buffer
			b.WriteString(`<main id="app">`)
			renderApp(&b, "", time.Now(), true)
			b.WriteString(`</main>`)
			_, _ = w.Write(b.Bytes())
		case "/manifest.webmanifest":
			h.Set("Cache-Control", "max-age=86400")
			h.Set("Content-Type", "application/manifest+json")
			_, _ = w.Write([]byte(phoneManifest))
		case "/icon.svg":
			h.Set("Cache-Control", "max-age=86400")
			h.Set("Content-Type", "image/svg+xml")
			_, _ = w.Write([]byte(logoSVG))
		default:
			http.NotFound(w, r)
		}
	})
}

var phoneManifest = `{"name":"` + pluginTitle + `","short_name":"` + pluginTitle + `","start_url":"/","scope":"/","display":"standalone",` +
	`"background_color":"#faf9f5","theme_color":"#faf9f5","icons":[{"src":"/icon.svg","sizes":"any","type":"image/svg+xml"}]}`

// renderPhoneShell is the page at the phone address. Like the status page shell it carries no
// account data: its script loads the stats from /data with the phone token from the link.
func renderPhoneShell() []byte {
	var b bytes.Buffer
	b.WriteString(`<!doctype html><html lang="en"><head><meta charset="utf-8">`)
	b.WriteString(`<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover"><meta name="color-scheme" content="light dark">`)
	b.WriteString(`<meta name="theme-color" content="#faf9f5" media="(prefers-color-scheme: light)"><meta name="theme-color" content="#1d1b18" media="(prefers-color-scheme: dark)">`)
	b.WriteString(`<link rel="manifest" href="/manifest.webmanifest"><link rel="icon" href="/icon.svg" type="image/svg+xml">`)
	b.WriteString(`<meta name="apple-mobile-web-app-title" content="` + pluginTitle + `"><meta name="mobile-web-app-capable" content="yes">`)
	b.WriteString(`<title>` + pluginTitle + `</title><style>` + pageStyles + phoneCSS + `</style></head><body>`)
	b.WriteString(`<div class="blobs" aria-hidden="true"><i></i><i></i><i></i><i></i><i></i></div>`)
	b.WriteString(`<div id="live" class="sr-only" role="status" aria-live="polite"></div>`)
	b.WriteString(`<main id="app"><header class="bar"><div class="bar-inner"><div class="brand"><span class="logo" aria-hidden="true"></span><div><h1>` + pluginTitle + `</h1><div class="sub" id="shell-status">Loading…</div></div></div></div></header></main>`)
	b.WriteString(`<noscript><p class="notice">This page needs JavaScript.</p></noscript>`)
	b.WriteString(`<script>` + phoneJS + `</script></body></html>`)
	return b.Bytes()
}

const phoneCSS = `
main{padding-bottom:max(40px,env(safe-area-inset-bottom))}
.notice.offline{background:var(--tint-info);border-color:var(--tint-info-line)}
`

// phoneJS keeps the token from the link on the phone, loads the stats every minute and when
// the page comes back into view, and shows the last stats it had when the PC is out of reach.
const phoneJS = `
(()=>{
const KEY='uiol-phone-token',CACHE='uiol-phone-page';
const get=k=>{try{return localStorage.getItem(k);}catch{return null;}};
const put=(k,v)=>{try{if(v===null)localStorage.removeItem(k);else localStorage.setItem(k,v);}catch{}};
let token=null;
const m=location.hash.match(/[#&]t=([A-Za-z0-9_-]+)/);
if(m){token=m[1];put(KEY,token);}
// Drop the token from the address bar, so it is not shared with a screenshot or bookmark.
if(location.hash)history.replaceState(null,'',location.pathname);
if(!token)token=get(KEY);
const shell=document.getElementById('app').cloneNode(true);
const say=msg=>{const app=shell.cloneNode(true);document.getElementById('app').replaceWith(app);app.querySelector('#shell-status').textContent=msg;};
const fmt=ms=>{ms=Math.abs(ms);const s=Math.floor(ms/1e3),m=Math.floor(s/60),h=Math.floor(m/60),d=Math.floor(h/24);
  if(s<60)return s+'s';if(m<60)return m+'m';if(h<48)return h+'h '+(m%60)+'m';return d+'d '+(h%24)+'h';};
const dateFmt=new Intl.DateTimeFormat(undefined,{weekday:'short',day:'numeric',month:'short',hour:'2-digit',minute:'2-digit'});
function tick(){const now=Date.now();
  document.querySelectorAll('time[data-in]').forEach(t=>{const ms=Date.parse(t.dateTime)-now;t.textContent=ms>0?'in '+fmt(ms):'now';});
  document.querySelectorAll('time[data-ago]').forEach(t=>{t.textContent=fmt(now-Date.parse(t.dateTime))+' ago';});
  document.querySelectorAll('time[data-date]:not([data-local])').forEach(t=>{t.textContent=dateFmt.format(new Date(t.dateTime));t.dataset.local='';});}
const PERIOD='uiol-cost-period';
function applyPeriod(){const v=get(PERIOD);
  const r=v&&document.querySelector('input[name="cost-period"][value="'+CSS.escape(v)+'"]');if(r)r.checked=true;}
document.addEventListener('change',e=>{if(e.target.name==='cost-period')put(PERIOD,e.target.value);});
const MORE='uiol-cost-accounts';
const applyMore=()=>{const v=get(MORE);document.querySelectorAll('details.cost-more').forEach(d=>d.open=v==='open');};
document.addEventListener('toggle',e=>{if(e.target.matches&&e.target.matches('details.cost-more')){
  if(get(MORE)!==(e.target.open?'open':'closed'))put(MORE,e.target.open?'open':'closed');
  document.querySelectorAll('details.cost-more').forEach(d=>{if(d.open!==e.target.open)d.open=e.target.open;});}},true);
function show(html,savedAt){
  const next=new DOMParser().parseFromString(html,'text/html').getElementById('app');if(!next)return;
  if(savedAt){const n=document.createElement('p');n.className='notice offline';
    const t=document.createElement('time');t.dateTime=new Date(savedAt).toISOString();t.dataset.ago='';
    n.append("Can't reach the PC right now, so these stats are from ",t,'. Check that this phone is on the same network as the PC.');
    const bar=next.querySelector('header.bar');if(bar)bar.after(n);else next.prepend(n);}
  document.getElementById('app').replaceWith(next);applyPeriod();applyMore();
  const live=document.getElementById('live');const w=next.querySelector('.notice');if(live&&w)live.textContent=w.textContent;}
let timer;
async function pull(){
  clearTimeout(timer);
  if(!token){say('Scan the QR code on the status page on your PC to open your stats here.');return;}
  try{
    const r=await fetch('/data',{cache:'no-store',headers:{Authorization:'Bearer '+token}});
    if(r.status===401){token=null;put(KEY,null);put(CACHE,null);
      say('This phone link was replaced. Scan the new QR code on the status page on your PC.');return;}
    if(!r.ok)throw new Error('HTTP '+r.status);
    const html=await r.text();show(html,0);put(CACHE,JSON.stringify({at:Date.now(),html}));
    document.documentElement.dataset.live='';
  }catch(e){let c=null;try{c=JSON.parse(get(CACHE)||'null');}catch{}
    if(c&&c.html)show(c.html,c.at);
    else say("Can't reach the PC. Check that this phone is on the same network as the PC and the proxy is running.");}
  finally{tick();if(token)timer=setTimeout(pull,60e3);}
}
document.addEventListener('visibilitychange',()=>{if(!document.hidden)pull();});
tick();setInterval(tick,15e3);pull();
})();
`

// phoneLink is the address in the QR code: the phone page with the token in the fragment,
// which the browser never sends to the server or in a referrer.
func phoneLink(ip string, port int, token string) string {
	return fmt.Sprintf("http://%s/#t=%s", net.JoinHostPort(ip, fmt.Sprint(port)), token)
}

// renderPhoneSection is the "On your phone" part of the status page. The status page needs the
// management key, so only its viewer sees the link and its token.
func renderPhoneSection(b *bytes.Buffer, cfg pluginConfig) {
	b.WriteString(`<section class="phone" id="phone" aria-labelledby="phone-title"><h2 id="phone-title">On your phone</h2>`)
	defer b.WriteString(`</section>`)
	if !cfg.PhoneAccess {
		fmt.Fprintf(b, `<p>See these stats on a phone on the same network as this PC: turn on <b>%s</b> in the plugin settings (Plugins → Installed → Edit config). A QR code to scan then appears here.</p>`, html.EscapeString(keyPhone))
		return
	}
	st := phoneSrv.status()
	port := cfg.phonePort()
	if !st.listening {
		msg := "Starting the phone page…"
		if st.err != "" {
			msg = fmt.Sprintf("The phone page could not open port %d, so it keeps trying: %s. If another program uses that port, choose another one in the plugin settings.", port, st.err)
		}
		fmt.Fprintf(b, `<p class="notice bad">%s<span>%s</span></p>`, alertIcon, html.EscapeString(msg))
		return
	}
	addrs := lanAddresses()
	if len(addrs) == 0 {
		b.WriteString(`<p>No local network address found for this PC. Connect it to Wi-Fi or a network cable, and this section shows a QR code.</p>`)
		return
	}
	token := phoneTokens.current(cfg.phonePath())
	link := phoneLink(addrs[0], port, token)
	svg, err := qrSVG(link)
	if err != nil {
		svg = ""
	}
	b.WriteString(`<div class="phone-card">` + svg + `<div>`)
	renderFirewallHint(b, addrs[0], port)
	b.WriteString(`<p><b>Scan with your phone's camera.</b> It opens your stats on a phone on the same network as this PC. They update every minute, and you can add the page to your home screen.</p>`)
	fmt.Fprintf(b, `<p class="meta">Or open <a href="%s" target="_blank" rel="noreferrer">%s</a> on the phone. The link carries a private code, so share it only with your own devices.</p>`,
		html.EscapeString(link), html.EscapeString(net.JoinHostPort(addrs[0], fmt.Sprint(port))))
	if len(addrs) > 1 {
		others := make([]string, 0, len(addrs)-1)
		for _, a := range addrs[1:] {
			others = append(others, fmt.Sprintf(`<a href="%s" target="_blank" rel="noreferrer">%s</a>`, html.EscapeString(phoneLink(a, port, token)), html.EscapeString(a)))
		}
		fmt.Fprintf(b, `<p class="meta">If the phone can't open it, this PC also has %s.</p>`, strings.Join(others, ", "))
	}
	b.WriteString(`<p class="phone-actions"><a class="btn ghost new-phone-link" href="status?action=new-phone-link">New phone link</a><span class="meta">Phones with the current link stop working until they scan the new code.</span></p>`)
	b.WriteString(`</div></div>`)
}

const phoneSectionCSS = `
.phone{margin-top:30px}
.phone h2{margin:0 6px 10px;font-size:20px;line-height:1.3;letter-spacing:-.01em}
.phone>p{margin:0;color:var(--muted)}
.phone-card{display:flex;flex-wrap:wrap;align-items:center;gap:20px;padding:20px;border-radius:28px;background:var(--glass);border:1px solid var(--line)}
.phone-card>div{flex:1 1 260px;min-width:0}
.phone-card p{margin:0 0 8px}
.phone-card a:not(.btn){color:inherit;font-weight:600;overflow-wrap:anywhere;text-underline-offset:2px}
.qr{flex:none;width:184px;height:184px;border-radius:16px;box-shadow:0 8px 20px -10px var(--shadow)}
.phone-actions{display:flex;flex-wrap:wrap;align-items:center;gap:8px 12px;margin-top:12px !important}
.phone-actions .meta{flex:1 1 200px}
`
