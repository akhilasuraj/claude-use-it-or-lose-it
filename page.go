package main

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"html"
	"math"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// The page is self-contained (no external assets): it is served through the plugin resource
// route and shown inside the management panel's iframe.

const pageCSS = `
:root{
  color-scheme:light dark;
  --bg:#faf9f5;--bg-2:#f0eee8;
  --ink:#2d2a26;--muted:#6d6760;
  --glass:rgb(255 255 255 / .58);--glass-strong:rgb(255 255 255 / .85);
  --line:rgb(45 42 38 / .11);--shadow:rgb(45 42 38 / .13);
  --lavender:#c9b8ff;--mint:#a6ead0;--peach:#ffcfae;--pink:#ffb6ca;--sky:#b7dcff;--butter:#fff0a6;
  --liquid-ok:#7fd9b5;--liquid-warm:#ffc46b;--liquid-hot:#ff8fab;
  --btn-ink:#2d2a26;--focus:#2d2a26;
  --blob-opacity:.34;
  --tint-bad:color-mix(in srgb,var(--pink) 34%,var(--glass));--tint-bad-line:color-mix(in srgb,var(--pink) 70%,transparent);
  --tint-warn:color-mix(in srgb,var(--butter) 50%,var(--glass));--tint-warn-line:color-mix(in srgb,#e0b400 45%,transparent);
  --tint-info:color-mix(in srgb,var(--lavender) 30%,var(--glass));--tint-info-line:color-mix(in srgb,var(--lavender) 75%,transparent);
  --icon-bad:#c0365e;--icon-warn:#9a7400;--icon-info:#6a52c8;
  ` + chartTokensLight + `
}
/*DARK*/
*{box-sizing:border-box}
html{scroll-padding-top:96px;scrollbar-color:var(--lavender) transparent;background:var(--bg-2)}
body{margin:0;min-height:100dvh;color:var(--ink);background:linear-gradient(160deg,var(--bg),var(--bg-2));
  font:15px/1.5 ui-rounded,"SF Pro Rounded","Nunito","Segoe UI Variable Text","Segoe UI",system-ui,sans-serif}
:focus-visible{outline:3px solid var(--focus);outline-offset:3px;border-radius:12px}
::selection{background:color-mix(in srgb,var(--lavender) 55%,transparent);color:var(--ink)}
.sr-only{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%);white-space:nowrap}

/* ---- floating bubbles ---- */
.blobs{position:fixed;inset:0;z-index:-1;overflow:clip;pointer-events:none}
.blobs i{position:absolute;border-radius:50%;filter:blur(36px);opacity:var(--blob-opacity)}
.blobs i:nth-child(1){width:340px;height:340px;background:var(--lavender);top:-80px;left:-60px;--dx:60px;--dy:40px;--t:26s}
.blobs i:nth-child(2){width:260px;height:260px;background:var(--mint);top:30%;right:-70px;--dx:-50px;--dy:70px;--t:31s}
.blobs i:nth-child(3){width:220px;height:220px;background:var(--peach);bottom:-60px;left:18%;--dx:70px;--dy:-50px;--t:23s}
.blobs i:nth-child(4){width:180px;height:180px;background:var(--pink);top:12%;left:46%;--dx:-40px;--dy:60px;--t:35s}
.blobs i:nth-child(5){width:140px;height:140px;background:var(--sky);bottom:14%;right:22%;--dx:40px;--dy:-40px;--t:28s}
@media (prefers-reduced-motion:no-preference){
  .blobs i{animation:drift var(--t) ease-in-out infinite alternate}
}
@keyframes drift{to{translate:var(--dx) var(--dy);scale:1.12}}
html[data-motion="paused"] *,html[data-motion="paused"] *::before,html[data-motion="paused"] *::after{animation-play-state:paused !important}

/* ---- sticky glass header ---- */
main{max-width:1080px;margin:0 auto;padding:0 16px 40px}
.bar{position:sticky;top:0;z-index:5;container-type:scroll-state;container-name:bar;padding-top:12px;margin:0 -4px}
.bar-inner{display:flex;flex-wrap:wrap;gap:12px;align-items:center;justify-content:space-between;
  padding:12px 14px 12px 16px;border-radius:28px;background:var(--glass);border:1px solid var(--line);
  -webkit-backdrop-filter:blur(18px) saturate(1.4);backdrop-filter:blur(18px) saturate(1.4);
  transition:box-shadow .3s,background-color .3s}
@container bar scroll-state(stuck:top){
  .bar-inner{background:var(--glass-strong);box-shadow:0 12px 32px -12px var(--shadow)}
}
.brand{display:flex;align-items:center;gap:12px;min-width:0}
.logo{flex:none;width:40px;height:40px;border-radius:50%;
  background:conic-gradient(from 200deg,var(--lavender),var(--pink),var(--peach),var(--mint),var(--sky),var(--lavender));
  box-shadow:inset 0 -6px 12px rgb(0 0 0 / .08),0 6px 16px -6px var(--shadow)}
h1{font-size:20px;line-height:1.2;margin:0;letter-spacing:-.015em}
.sub{color:var(--muted);font-size:13px}
.actions{display:flex;gap:8px;align-items:center;flex-wrap:wrap}
.btn{--spring:linear(0,.016 .5%,.06 1%,.226 2%,1.116 5.4%,1.375 6.6%,1.527 7.7%,1.565 8.2%,1.585 8.8%,1.581 9.3%,1.559 9.8%,1.458 10.9%,.937 14.3%,.784 15.5%,.693 16.6%,.67 17.1%,.657 17.7%,.671 18.7%,.729 19.8%,1.042 23.3%,1.13 24.5%,1.182 25.6%,1.201 26.7%,1.192 27.7%,1.156 28.8%,.977 32.2%,.925 33.4%,.894 34.5%,.882 35.6%,.887 36.6%,.907 37.7%,1.045 42.4%,1.069 44.5%,1.059 46.3%,.979 50.9%,.96 53.4%,.966 55.3%,1.013 59.9%,1.024 62.3%,.986 71.2%,1.008 79.9%,.995 88.9%,1);
  appearance:none;border:0;cursor:pointer;font:inherit;font-weight:700;font-size:14px;text-decoration:none;
  display:inline-flex;align-items:center;gap:8px;min-height:40px;padding:8px 16px;border-radius:999px;color:var(--btn-ink);
  background:linear-gradient(135deg,var(--lavender),var(--pink));box-shadow:inset 0 2px 0 rgb(255 255 255 / .45),0 8px 18px -8px var(--shadow);
  transition:scale .3s ease-out;transition-timing-function:var(--spring)}
.btn.ghost{background:var(--glass-strong);color:var(--ink);box-shadow:inset 0 0 0 1px var(--line)}
@media (prefers-reduced-motion:no-preference){
  .btn:hover{scale:1.06}
  .btn:active{scale:.96}
  .btn{transition-duration:.8s}
}
.btn .dot{width:10px;height:10px;border-radius:50%;background:currentColor;opacity:.7}
html[data-busy] .btn.refresh .dot{animation:pulse 1s ease-in-out infinite alternate}
@keyframes pulse{to{scale:1.6;opacity:.25}}

/* ---- notices ---- */
.notice{margin:14px 0 0;padding:10px 14px;border-radius:18px;background:var(--glass);border:1px solid var(--line)}
.notice:has(> .ic){display:flex;gap:10px;align-items:flex-start}
.ic{flex:none;width:18px;height:18px;margin-top:2px}
.notice.bad{background:var(--tint-bad);border-color:var(--tint-bad-line)}
.notice.bad .ic{color:var(--icon-bad)}
.notice.shadow,.notice.update{background:var(--tint-info);border-color:var(--tint-info-line)}
.update-row{display:flex;flex-wrap:wrap;align-items:center;gap:8px 12px;margin-top:12px}
.notice.unused{background:var(--tint-warn);border-color:var(--tint-warn-line)}
.notice.unused .ic{color:var(--icon-warn)}
.notice a{color:inherit;font-weight:600;text-underline-offset:2px}
.keyform{display:flex;flex-wrap:wrap;align-items:center;gap:10px}
.keyform input{flex:1 1 220px;min-width:0;padding:8px 12px;border-radius:12px;border:1px solid var(--line);background:var(--glass-strong);color:var(--ink);font:inherit}
.about-view code{font-size:12px;overflow-wrap:anywhere}

/* ---- hero bubble ---- */
.hero{display:grid;grid-template-columns:auto 1fr;gap:20px;align-items:center;margin:18px 0;padding:20px;border-radius:32px;
  background:var(--glass);border:1px solid var(--line);box-shadow:0 18px 40px -24px var(--shadow)}
.hero .bubble{--size:120px}
.hero-title{display:flex;flex-wrap:wrap;align-items:center;gap:4px 10px;margin-bottom:4px}
.hero h2{margin:0;font-size:clamp(18px,4.5cqi,24px);line-height:1.25;overflow-wrap:anywhere;min-width:0}
.hero p{margin:0;color:var(--muted)}
.hero time{white-space:nowrap}
.hero .hero-warn{display:flex;gap:8px;align-items:flex-start;width:fit-content;margin-top:12px;padding:8px 12px;border-radius:16px;
  background:var(--tint-warn);border:1px solid var(--tint-warn-line);color:var(--ink);font-weight:600}
.hero-warn .ic{color:var(--icon-warn);margin-top:1px}
.chips{display:flex;flex-wrap:wrap;gap:6px;margin-top:10px}
.chip{font-size:12.5px;font-weight:600;padding:3px 10px;border-radius:999px;background:var(--glass-strong);border:1px solid var(--line)}
.hero-wrap{container-type:inline-size}
@container (width < 460px){.hero{grid-template-columns:1fr;justify-items:center;text-align:center}.chips,.hero-title{justify-content:center}.hero .hero-warn{margin-inline:auto;text-align:start}}

/* ---- liquid bubble gauge ---- */
.bubble{--size:48px;--fill:0%;--liquid:var(--liquid-ok);position:relative;flex:none;width:var(--size);height:var(--size);border-radius:50%;
  overflow:clip;background:radial-gradient(circle at 50% 120%,color-mix(in srgb,var(--liquid) 18%,transparent),transparent 70%),var(--glass-strong);
  box-shadow:inset 0 0 0 2px color-mix(in srgb,var(--liquid) 55%,transparent),0 8px 20px -10px var(--shadow)}
.bubble::before,.bubble::after{content:"";position:absolute;left:50%;width:220%;aspect-ratio:1;
  top:calc(100% - var(--fill));translate:-50% 0;border-radius:42%}
.bubble::before{background:var(--liquid);opacity:.95}
.bubble::after{background:color-mix(in srgb,var(--liquid) 55%,white);opacity:.55;border-radius:38%;top:calc(100% - var(--fill) - 3%)}
@media (prefers-reduced-motion:no-preference){
  .bubble::before{animation:wave 7s linear infinite}
  .bubble::after{animation:wave 11s linear infinite reverse}
}
@keyframes wave{to{rotate:360deg}}
.tone-warm{--liquid:var(--liquid-warm)}
.tone-hot{--liquid:var(--liquid-hot)}

/* ---- table as bubble rows ---- */
.table-wrap{container-type:inline-size;container-name:tbl;overflow-x:auto;border-radius:28px}
table{width:100%;border-collapse:separate;border-spacing:0 10px}
caption{text-align:left;font-weight:800;font-size:20px;line-height:1.3;letter-spacing:-.01em;padding:4px 6px 0}
thead th{font-size:11.5px;font-weight:800;letter-spacing:.06em;text-transform:uppercase;color:var(--muted);text-align:left;padding:6px 14px 0}
tbody th,tbody td{background:var(--glass);padding:14px;text-align:left;vertical-align:middle;
  border-block:1px solid var(--line);-webkit-backdrop-filter:blur(10px);backdrop-filter:blur(10px)}
tbody th{border-inline-start:1px solid var(--line);border-radius:24px 0 0 24px;font-weight:600}
tbody td:last-child{border-inline-end:1px solid var(--line);border-radius:0 24px 24px 0}
tbody tr.is-inuse th,tbody tr.is-inuse td{background:color-mix(in srgb,var(--mint) 30%,var(--glass))}
.acct{display:flex;align-items:center;gap:12px;min-width:0}
.rank{flex:none;display:grid;place-items:center;width:34px;height:34px;border-radius:50%;font-weight:800;font-variant-numeric:tabular-nums;
  background:var(--lavender);color:#2b2540;box-shadow:inset 0 2px 0 rgb(255 255 255 / .5)}
tr.is-inuse .rank{background:var(--mint);color:#1f3b30}
.name{display:block;overflow-wrap:break-word}
.meta{display:block;color:var(--muted);font-size:12.5px;font-weight:400}
.gauge{display:flex;align-items:center;gap:10px}
.pct{font-weight:700;font-variant-numeric:tabular-nums}
.num{font-variant-numeric:tabular-nums;font-weight:700}

/* native <progress>, fully custom styled */
progress{--progress-bar-radius:1e5px;--progress-bar-fill:var(--liquid);--liquid:var(--liquid-ok);
  appearance:none;border:0 solid;overflow:clip;display:block;inline-size:120px;block-size:10px;margin-top:6px;
  border-radius:var(--progress-bar-radius);background:color-mix(in srgb,var(--lavender) 22%,transparent);box-shadow:inset 0 1px 2px rgb(0 0 0 / .1)}
progress::-webkit-progress-bar{background:transparent}
progress::-webkit-progress-value{background:var(--progress-bar-fill);border-radius:var(--progress-bar-radius);transition:inline-size .3s}
progress::-moz-progress-bar{background:var(--progress-bar-fill);border-radius:var(--progress-bar-radius)}

.pill{display:inline-block;font-size:12.5px;font-weight:700;padding:3px 10px;border-radius:999px}
.pill.ok{background:var(--mint);color:#1f3b30}
.pill.warn{background:var(--butter);color:#4a3d00}
.pill.bad{background:var(--pink);color:#4a1424}
.pill.next{background:var(--lavender);color:#2d2a26}
.pill.idle{background:var(--glass-strong);color:var(--ink);box-shadow:inset 0 0 0 1px var(--line)}

/* first paint only: rows pop in with a spring */
@media (prefers-reduced-motion:no-preference){
  html:not([data-live]) tbody tr{animation:pop .7s backwards;animation-delay:calc(var(--i) * 70ms);
    animation-timing-function:linear(0,.25 7%,.78 17%,1.06 27%,1.1 33%,1.03 45%,.99 60%,1)}
}
@keyframes pop{from{opacity:0;translate:0 14px;scale:.97}}

/* medium: still a table, so the figures can be compared down each column; just tighter */
@container tbl (600px <= width < 700px){
  table{border-spacing:0 8px}
  thead th{font-size:10.5px;padding:4px 8px 0;white-space:nowrap}
  tbody th,tbody td{padding:10px 8px}
  tbody th{padding-inline-start:12px;border-radius:20px 0 0 20px}
  tbody td:last-child{padding-inline-end:12px;border-radius:0 20px 20px 0}
  .acct{gap:8px}
  .rank{width:26px;height:26px;font-size:12.5px}
  .name{font-size:13px}
  .meta{font-size:11px}
  .gauge{gap:6px}
  .gauge .bubble{--size:26px}
  progress{inline-size:64px;block-size:6px;margin-top:4px}
  .pill{font-size:11.5px;padding:2px 8px;white-space:nowrap}
}

/* narrow: each account becomes a short row: name and status, then the figures side by side */
@container tbl (width < 600px){
  table,thead,tbody,tr,th,td,caption{display:block}
  thead{display:none}
  caption{padding-bottom:10px}
  table{border-spacing:0}
  tbody tr{display:flex;flex-wrap:wrap;align-items:center;padding:12px 16px 14px;margin-block-end:10px;
    border-radius:22px;background:var(--glass);border:1px solid var(--line);overflow:clip}
  /* a full-width break between the name line and the figures */
  tbody tr::before{content:"";order:1;flex-basis:100%}
  tbody tr.is-inuse{background:color-mix(in srgb,var(--mint) 30%,var(--glass))}
  tbody th,tbody td,tbody tr.is-inuse th,tbody tr.is-inuse td{background:transparent;border:0;border-radius:0;-webkit-backdrop-filter:none;backdrop-filter:none}
  tbody th{flex:1 1 0;min-width:0;padding:0}
  tbody td:last-child{order:0;flex:none;margin-inline-start:10px;margin-top:0;padding:0;border:0}
  tbody td{order:2;flex:1 1 25%;min-width:0;align-self:stretch;display:flex;flex-direction:column;align-items:flex-start;gap:2px;margin-top:10px;padding:10px 10px 0 0;border-top:1px solid var(--line)}
  tbody td::before{content:attr(data-label);font-size:10.5px;font-weight:800;letter-spacing:.05em;text-transform:uppercase;color:var(--muted)}
  tbody td:last-child::before{content:none}
  .acct .meta{display:none}
  .rank{width:28px;height:28px;font-size:13px}
  td .meta{font-size:11.5px}
  .gauge{gap:8px}
  .gauge .bubble{--size:26px}
  progress{inline-size:100%;max-inline-size:110px;block-size:7px;margin-top:4px}
}
/* phone width: the figures in two columns */
@container tbl (width < 440px){
  tbody td{flex-basis:50%}
  tbody td:nth-child(4),tbody td:nth-child(5){border-top:0;padding-top:0}
}

/* ---- tabs ---- */
.tabs{display:flex;gap:2px;width:max-content;max-width:100%;margin:18px 0 4px;padding:3px;overflow-x:auto;scrollbar-width:none;
  border:1px solid var(--line);border-radius:999px;background:var(--glass)}
.tabs button{flex:none;padding:7px 14px;border:0;border-radius:999px;background:none;color:var(--muted);font:inherit;font-size:14px;font-weight:700;cursor:pointer}
.tabs button:hover{color:var(--ink)}
.tabs button[aria-selected="true"]{background:var(--lavender);color:#2b2540}
.tabs button:focus-visible{outline-offset:-3px;border-radius:999px}
.view[hidden]{display:none}
.view>.weeks{margin-top:18px}
/* ---- about ---- */
.about-view{max-width:1080px;margin:0 auto;padding:0 16px 40px}
html[data-tab="about"] main{padding-bottom:0}
.about-view section{margin-top:18px}
.about-view h2{margin:0 6px 10px;font-size:20px;line-height:1.3;letter-spacing:-.01em}
.topics{display:grid;gap:8px}
.topic{border-radius:20px;background:var(--glass);border:1px solid var(--line)}
.topic summary{display:flex;align-items:center;justify-content:space-between;gap:12px;padding:12px 16px;list-style:none;font-weight:700;cursor:pointer;border-radius:20px}
.topic summary::-webkit-details-marker{display:none}
.topic .chev{flex:none;width:18px;height:18px;color:var(--muted)}
.topic[open] .chev{rotate:90deg}
.topic p{margin:0;padding:0 16px 14px;max-width:70ch;color:var(--muted);font-size:14px}
.about-settings{padding:16px 18px;border-radius:24px;background:var(--glass);border:1px solid var(--line)}
.about-settings h2{margin:0 0 4px}
.about-settings .update-row{margin-top:4px}
.about-settings>.meta{margin-top:12px;font-size:13px}
.about-settings a{color:inherit;font-weight:600;text-underline-offset:2px}
/* motion switch */
.setting{display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:12px;padding-top:12px;border-top:1px solid var(--line);color:var(--ink);font-weight:600;cursor:pointer}
.setting .meta{font-weight:400}
.setting input{appearance:none;flex:none;position:relative;width:44px;height:26px;margin:0;border-radius:999px;cursor:pointer;
  background:color-mix(in srgb,var(--muted) 30%,transparent);box-shadow:inset 0 0 0 1px var(--line);transition:background-color .2s}
.setting input::before{content:"";position:absolute;top:3px;left:3px;width:20px;height:20px;border-radius:50%;background:#fff;
  box-shadow:0 1px 3px rgb(0 0 0 / .25);transition:translate .2s ease-out}
.setting input:checked{background:var(--mint)}
.setting input:checked::before{translate:18px 0}
.setting:has(input:disabled){cursor:default}
.setting input:disabled{cursor:default;opacity:.55}
@media (prefers-reduced-motion:no-preference){
  .chev{transition:rotate .2s ease-out}
  .tabs button{transition:background-color .2s,color .2s}
}
`

// darkTokens match the panel's dark theme; they also apply when the OS is dark and no panel theme is set.
const darkTokens = `
    --bg:#1d1b18;--bg-2:#151412;
    --ink:#f6f4f1;--muted:#c9c3bb;
    --glass:rgb(42 39 35 / .66);--glass-strong:rgb(46 42 38 / .9);
    --line:rgb(246 244 241 / .1);--shadow:rgb(0 0 0 / .42);
    --lavender:#a898e0;--mint:#6fc7a4;--peach:#e3a27f;--pink:#e08ea4;--sky:#86afd8;--butter:#d6c46a;
    --liquid-ok:#6fcfa8;--liquid-warm:#eeb257;--liquid-hot:#ee839d;
    --btn-ink:#151412;--focus:#f6f4f1;
    --blob-opacity:.14;
    --tint-bad:color-mix(in srgb,var(--pink) 13%,var(--glass-strong));--tint-bad-line:color-mix(in srgb,var(--pink) 45%,transparent);
    --tint-warn:color-mix(in srgb,var(--butter) 11%,var(--glass-strong));--tint-warn-line:color-mix(in srgb,var(--butter) 40%,transparent);
    --tint-info:color-mix(in srgb,var(--lavender) 13%,var(--glass-strong));--tint-info-line:color-mix(in srgb,var(--lavender) 45%,transparent);
    --icon-bad:var(--pink);--icon-warn:var(--butter);--icon-info:var(--lavender);
` + chartTokensDark

// whiteTokens match the panel's "white" theme: pure white surfaces, same pastel accents.
const whiteTokens = `
    --bg:#ffffff;--bg-2:#f6f6f6;
    --glass:rgb(255 255 255 / .7);--glass-strong:rgb(255 255 255 / .9);
    --line:rgb(0 0 0 / .1);--shadow:rgb(0 0 0 / .1);
    --blob-opacity:.24;--surface:#ffffff;
`

// pageStyles is pageCSS with the dark palette wired to both the OS setting and data-theme,
// which the inline head script copies from the management panel's own theme switcher.
var pageStyles = strings.Replace(pageCSS, "/*DARK*/",
	"@media (prefers-color-scheme:dark){:root:not([data-theme]){"+darkTokens+"}}\n"+
		":root[data-theme=\"dark\"]{color-scheme:dark;"+darkTokens+"}\n"+
		":root[data-theme=\"light\"]{color-scheme:light}\n"+
		":root[data-theme=\"white\"]{color-scheme:light;"+whiteTokens+"}\n", 1) + chartCSS + costCSS

// themeJS runs in <head> before first paint so the page never flashes the wrong theme.
// The page is served from the panel's origin, so it can read the panel's <html data-theme>
// ("dark", "white", or absent for the default cream light theme; "auto" is already resolved by the panel) and follow
// later switches. Opened on its own (or if access is blocked) it falls back to the OS setting.
const themeJS = `
(()=>{const root=document.documentElement;let p;
try{if(window.parent!==window)p=window.parent.document.documentElement;}catch{}
if(!p)return;
const sync=()=>{const t=p.getAttribute('data-theme');root.dataset.theme=t==='dark'||t==='white'?t:'light';};
sync();new MutationObserver(sync).observe(p,{attributes:true,attributeFilter:['data-theme']});})();
`

// alertIcon and hourglassIcon lead the warning notices, so their meaning never rests on colour alone.
const alertIcon = `<svg class="ic" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="9.5"/><path d="M12 7v6"/><circle cx="12" cy="16.6" r=".6" fill="currentColor"/></svg>`
const hourglassIcon = `<svg class="ic" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6.5 3h11M6.5 21h11"/><path d="M7.5 3c0 5 9 6 9 9s-9 4-9 9M16.5 3c0 5-9 6-9 9s9 4 9 9"/></svg>`

// pageJS updates the page in place instead of reloading: live countdowns, periodic refresh of
// the content, an in-place "Refresh now", the tabs, and the motion switch in the About tab.
const pageJS = `
(()=>{
const root=document.documentElement;
const live=document.getElementById('live');
const fmt=ms=>{ms=Math.abs(ms);const s=Math.floor(ms/1e3),m=Math.floor(s/60),h=Math.floor(m/60),d=Math.floor(h/24);
  if(s<60)return s+'s';if(m<60)return m+'m';if(h<48)return h+'h '+(m%60)+'m';return d+'d '+(h%24)+'h';};
function tick(){const now=Date.now();
  document.querySelectorAll('time[data-in]').forEach(t=>{const ms=Date.parse(t.dateTime)-now;t.textContent=ms>0?'in '+fmt(ms):'now';});
  document.querySelectorAll('time[data-ago]').forEach(t=>{t.textContent=fmt(now-Date.parse(t.dateTime))+' ago';});
  document.querySelectorAll('time[data-date]:not([data-local])').forEach(t=>{t.textContent=dateFmt.format(new Date(t.dateTime));t.dataset.local='';});}
const dateFmt=new Intl.DateTimeFormat(undefined,{weekday:'short',day:'numeric',month:'short',hour:'2-digit',minute:'2-digit'});
// The account data comes from a management route, which needs the management key. The page
// shell itself, served without authentication, carries none.
const DATA='/v0/management/claude-use-it-or-lose-it/status';
const SESSION_KEY='uiol-key';
// The stored panel value whose key was refused, so a stale key is not retried: the proxy bans
// the address from the whole management API after a few refused keys.
const PANEL_BAD='uiol-panel-key-refused';
const shell=document.getElementById('app').cloneNode(true);
// A header value must be printable ASCII, or fetch throws before sending anything.
const sendable=k=>/^[ -~]+$/.test(k);
function managementKey(){
  try{const k=sessionStorage.getItem(SESSION_KEY);if(k&&sendable(k))return {key:k};}catch{}
  // A key the panel remembers is kept in localStorage under a fixed XOR (the panel notes it
  // is not a security boundary). Read it so the page works without asking.
  try{const raw=localStorage.getItem('cli-proxy-auth');
    if(raw&&raw.startsWith('enc::v2::')&&localStorage.getItem(PANEL_BAD)!==raw){
      const salt=new TextEncoder().encode('cli-proxy-api-webui::secure-storage|'+location.host);
      const bin=atob(raw.slice(9));const out=new Uint8Array(bin.length);
      for(let i=0;i<bin.length;i++)out[i]=bin.charCodeAt(i)^salt[i%salt.length];
      const st=JSON.parse(new TextDecoder().decode(out));const k=st&&st.state&&st.state.managementKey;
      if(k&&sendable(String(k)))return {key:String(k),panel:raw};}}catch{}
  return null;}
let timer,asking=false,lastTry=0,lastGood=0;
// showShell stops updates and shows msg on the empty page, with the key form if form is set.
function showShell(msg,form){
  if(asking)return;asking=true;clearTimeout(timer);
  lastGood=0;const app=shell.cloneNode(true);document.getElementById('app').replaceWith(app);
  app.querySelector('#shell-status').textContent=msg;
  if(form){app.querySelector('#keyform').hidden=false;app.querySelector('#key').focus();}}
const askKey=msg=>showShell(msg,true);
const every=()=>(Number(root.dataset.reload)||60)*1e3;
// A hidden tab does not update; it catches up when it is shown again.
function schedule(){clearTimeout(timer);if(asking||document.hidden)return;
  timer=setTimeout(()=>pull(''),Math.max(0,lastTry+every()-Date.now()));}
document.addEventListener('visibilitychange',schedule);
// showStale says above the figures that they are no longer current. A good update replaces the
// whole content, and this notice with it.
function showStale(why){
  if(!lastGood)return;let n=document.getElementById('offline');
  if(!n){n=document.createElement('p');n.id='offline';n.className='notice bad';
    const bar=document.querySelector('#app header.bar');if(bar)bar.after(n);}
  const t=document.createElement('time');t.dateTime=new Date(lastGood).toISOString();t.dataset.ago='';
  const s=document.createElement('span');s.append('Could not update: '+why+'. These figures are from ',t,'.');
  n.replaceChildren(s);}
const reason=e=>e.name==='TimeoutError'?'the proxy did not answer':e instanceof TypeError?"the proxy can't be reached":e.message;
async function pull(query){
  if(asking)return;
  const cred=managementKey();
  if(!cred){askKey('Enter the management key to see your accounts.');return;}
  root.dataset.busy='';lastTry=Date.now();
  try{
    const r=await fetch(DATA+query,{cache:'no-store',signal:AbortSignal.timeout(20e3),headers:{Authorization:'Bearer '+cred.key}});
    if(r.status===401){
      try{if(cred.panel)localStorage.setItem(PANEL_BAD,cred.panel);else sessionStorage.removeItem(SESSION_KEY);}catch{}
      askKey('That management key was not accepted.');return;}
    if(r.status===403){
      // Not a wrong key: the proxy refuses this address (remote management off, or banned
      // after too many refused keys). Asking for another key would not help.
      let why='';try{why=(await r.json()).error||'';}catch{}
      showShell('The proxy refused access'+(why?': '+why:'.'),false);return;}
    if(!r.ok)throw new Error('HTTP '+r.status);
    const doc=new DOMParser().parseFromString(await r.text(),'text/html');
    const next=doc.getElementById('app');if(!next)throw new Error('unexpected answer');
    const had=document.activeElement,focusId=had&&had.id,point=had&&had.dataset.at;lastGood=Date.now();
    const chart=point!==undefined&&next.querySelector('#'+CSS.escape(focusId));if(chart)chart.dataset.at=point;
    document.getElementById('app').replaceWith(next);applyPeriod();applyMore();applyTab(currentTab(),false);placeUpdateNote();if(window.bindCharts)window.bindCharts();
    if(!updateAsked){updateAsked=true;checkUpdate(false);}
    root.dataset.reload=doc.documentElement.dataset.reload||'60';
    const n=next.querySelector('.notice');if(n&&live)live.textContent=n.textContent;
    if(focusId){const el=document.getElementById(focusId);if(el)el.focus({preventScroll:true});}
  }catch(e){const why=reason(e);if(live)live.textContent='Could not update: '+why;showStale(why);
    const st=document.getElementById('shell-status');if(st)st.textContent='Could not load: '+why;}
  finally{delete root.dataset.busy;root.dataset.live='';tick();schedule();}
}
document.addEventListener('click',e=>{
  const a=e.target.closest('a.refresh');if(a){e.preventDefault();pull('?action=refresh');return;}
  if(e.target.closest('#update-check')){checkUpdate(true);return;}
  // Inside the panel, open its page by route so it works wherever the panel is served from.
  const p=e.target.closest('a[data-panel]');
  if(p&&e.button===0&&!e.ctrlKey&&!e.metaKey&&!e.shiftKey){try{if(window.parent!==window){window.parent.location.hash=p.dataset.panel;e.preventDefault();}}catch{}}
});
// Tabs. The server always renders Overview; the viewer's tab comes from the address (#this-week)
// or from the last visit, and is put back after every update.
const TABS=['overview','this-week','about'],TAB='uiol-tab';
function currentTab(){const h=location.hash.slice(1);if(TABS.includes(h))return h;
  let v=null;try{v=localStorage.getItem(TAB);}catch{}return TABS.includes(v)?v:'overview';}
function applyTab(name,focus){
  const bar=document.querySelector('#app .tabs');
  // No tab bar (the key form): keep About out of the way.
  if(!bar){document.querySelectorAll('[data-view]').forEach(v=>v.hidden=true);delete root.dataset.tab;return;}
  if(!TABS.includes(name))name='overview';
  bar.querySelectorAll('[role="tab"]').forEach(t=>{const on=t.dataset.tab===name;
    t.setAttribute('aria-selected',on);t.tabIndex=on?0:-1;if(on&&focus)t.focus();});
  document.querySelectorAll('[data-view]').forEach(v=>v.hidden=v.dataset.view!==name);
  root.dataset.tab=name;}
function pickTab(name,focus){try{localStorage.setItem(TAB,name);}catch{}
  history.replaceState(null,'',name==='overview'?location.pathname+location.search:'#'+name);applyTab(name,focus);}
document.addEventListener('click',e=>{const t=e.target.closest('[role="tab"][data-tab]');if(t)pickTab(t.dataset.tab,false);});
document.addEventListener('keydown',e=>{const t=e.target.closest('[role="tab"][data-tab]');if(!t)return;
  const i=TABS.indexOf(t.dataset.tab);let j;
  if(e.key==='ArrowRight')j=(i+1)%TABS.length;else if(e.key==='ArrowLeft')j=(i+TABS.length-1)%TABS.length;
  else if(e.key==='Home')j=0;else if(e.key==='End')j=TABS.length-1;else return;
  e.preventDefault();pickTab(TABS[j],true);});
window.addEventListener('hashchange',()=>applyTab(currentTab(),false));
// The per-account breakdown stays open or closed as the viewer left it.
const MORE='uiol-cost-accounts';
function applyMore(){let v=null;try{v=localStorage.getItem(MORE);}catch{}
  document.querySelectorAll('details.cost-more').forEach(d=>d.open=v==='open');}
document.addEventListener('toggle',e=>{if(e.target.matches&&e.target.matches('details.cost-more')){
  const v=e.target.open?'open':'closed';try{if(localStorage.getItem(MORE)!==v)localStorage.setItem(MORE,v);}catch{}
  document.querySelectorAll('details.cost-more').forEach(d=>{if(d.open!==e.target.open)d.open=e.target.open;});}},true);
// Motion switch lives in the About view (outside #app), so it survives in-place refreshes.
const sw=document.getElementById('motion');
// The 'rs-motion' key predates the plugin's current name; renaming it would reset viewers' saved choice.
try{if(localStorage.getItem('rs-motion')==='paused')root.dataset.motion='paused';}catch{}
// When the system asks for reduced motion the background never moves, so the switch shows off
// and can't be changed; the viewer's own choice is kept for when the system setting changes.
const reduced=window.matchMedia('(prefers-reduced-motion: reduce)');
function showMotion(){if(!sw)return;const note=document.getElementById('motion-note');
  sw.disabled=reduced.matches;sw.checked=!reduced.matches&&root.dataset.motion!=='paused';
  if(note)note.textContent=reduced.matches?'Off because your system reduces motion. Turn on animation effects in your system settings to use it.':'Also off when your system reduces motion.';}
if(sw){showMotion();reduced.addEventListener('change',showMotion);
  sw.addEventListener('change',()=>{if(sw.checked)delete root.dataset.motion;else root.dataset.motion='paused';
    try{localStorage.setItem('rs-motion',sw.checked?'on':'paused');}catch{}});}
// Updates. The proxy's plugin store remembers each plugin's latest release for an hour, and
// the panel never asks it to look again, so a new release can take an hour to show there.
// After the first load the page asks the store without forcing a look (no network call unless
// that hour is up); the button forces one, which also makes the panel's Store page show the
// Update button straight away.
const STORE_PATHS=['/v8/management/plugins/store','/v0/management/plugin-store'];
let updateAsked=false,updateNote=null;
const bare=v=>String(v||'').trim().replace(/^v/i,'');
function placeUpdateNote(){if(!updateNote)return;const h=document.querySelector('#app header.bar');
  if(h)h.after(updateNote);}
async function checkUpdate(force){
  const btn=document.getElementById('update-check'),out=document.getElementById('update-status');
  const id=btn&&btn.dataset.plugin,mine=btn&&btn.dataset.version;const cred=managementKey();
  if(!id||!cred){if(force&&out)out.textContent='Enter the management key first.';return;}
  if(force){btn.disabled=true;if(out)out.textContent='Checking…';}
  try{let r;
    for(const p of STORE_PATHS){
      r=await fetch(p+(force?'?refresh=true':''),{cache:'no-store',headers:{Authorization:'Bearer '+cred.key}});
      if(r.status!==404)break;}
    if(!r.ok)throw new Error(r.status===401||r.status===403?'the proxy refused the request':'HTTP '+r.status);
    const list=((await r.json())||{}).plugins||[];
    const me=list.find(p=>p.id===id&&p.installed)||list.find(p=>p.id===id);
    if(!me){if(out)out.textContent='This plugin is not in the plugin store list.';return;}
    const latest=bare(me.version),have=bare(me.installed_version)||mine;
    if(me.update_available&&latest){
      if(out)out.textContent='Version '+latest+' is available. You have '+have+'.';
      if(!updateNote){updateNote=document.createElement('section');updateNote.className='notice update';
        updateNote.setAttribute('aria-label','Update available');}
      updateNote.replaceChildren();const b=document.createElement('b');b.textContent='Version '+latest+' is available.';
      const a=document.createElement('a');a.href='/management.html#/plugins?view=store';a.dataset.panel='#/plugins?view=store';
      a.target='_top';a.textContent='Open the plugin store';
      updateNote.append(b,' You have '+have+'. ',a,' and click Update.');placeUpdateNote();
    }else{
      if(out)out.textContent=force?'You have the latest version, '+(have||latest)+'.':out.textContent;
      if(updateNote){updateNote.remove();updateNote=null;}}
  }catch(e){if(force&&out)out.textContent='Could not check for updates: '+e.message+'.';}
  finally{if(btn)btn.disabled=false;}}
// The API value period the viewer picked, kept across updates and visits.
const PERIOD='uiol-cost-period';
function applyPeriod(){try{const v=localStorage.getItem(PERIOD);
  const r=v&&document.querySelector('input[name="cost-period"][value="'+CSS.escape(v)+'"]');if(r)r.checked=true;}catch{}}
document.addEventListener('change',e=>{if(e.target.name==='cost-period'){try{localStorage.setItem(PERIOD,e.target.value);}catch{}}});
document.addEventListener('submit',e=>{
  if(e.target.id!=='keyform')return;e.preventDefault();
  const v=e.target.querySelector('#key').value.trim();if(!v)return;
  if(!sendable(v)){document.getElementById('shell-status').textContent='A management key uses only letters, digits and symbols.';return;}
  try{sessionStorage.setItem(SESSION_KEY,v);}catch{}
  asking=false;pull('');
});
tick();setInterval(tick,15e3);pull('');
})();
`

func toneClass(pct float64) string {
	switch {
	case pct >= 90:
		return "tone-hot"
	case pct >= 70:
		return "tone-warm"
	default:
		return ""
	}
}

func bubbleHTML(pct float64, size int) string {
	clamped := math.Max(0, math.Min(100, pct))
	sizeStyle := ""
	if size > 0 {
		sizeStyle = fmt.Sprintf("--size:%dpx;", size)
	}
	return fmt.Sprintf(`<span class="bubble %s" style="%s--fill:%.0f%%" aria-hidden="true"></span>`,
		toneClass(pct), sizeStyle, clamped)
}

// breakableLabel escapes an account label and lets long e-mail addresses wrap at the "@"
// rather than mid-word.
func breakableLabel(label string) string {
	return strings.Replace(html.EscapeString(label), "@", "<wbr>@", 1)
}

// dateTag shows a date and time. The page script rewrites it in the viewer's own time zone,
// since the proxy may run elsewhere (for example in a container on UTC).
func dateTag(t time.Time) string {
	return timeTag(t, "data-date", t.Local().Format("Mon 2 Jan, 15:04"))
}

// inTag shows how long until t ("in 2h 5m"); agoTag how long since t ("3m ago"). The page
// script keeps both current.
func inTag(t, now time.Time) string {
	return timeTag(t, "data-in", "in "+humanDuration(t.Sub(now)))
}

func agoTag(t, now time.Time) string {
	return timeTag(t, "data-ago", humanDuration(now.Sub(t))+" ago")
}

func timeTag(t time.Time, attr, text string) string {
	return fmt.Sprintf(`<time datetime="%s" %s>%s</time>`, t.UTC().Format(time.RFC3339), attr, html.EscapeString(text))
}

// elementID is a stable id for an account's element, so the page script can put the focus back
// on it after an update, whatever the order is by then.
func elementID(prefix, label string) string {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(label)))
	return fmt.Sprintf("%s-%08x", prefix, h.Sum32())
}

func renderPage(notice string, now time.Time) []byte {
	var app bytes.Buffer
	reload := renderApp(&app, notice, now)
	var b bytes.Buffer
	pageStart(&b, reload)
	b.Write(app.Bytes())
	pageEnd(&b)
	return b.Bytes()
}

// renderApp writes the content of #app and returns how many seconds the page waits before it
// updates.
func renderApp(b *bytes.Buffer, notice string, now time.Time) int {
	cfg := loadedConfig()
	accounts := snapshotAccounts()

	state.mu.RLock()
	lastRun, nextRun, running, lastErr := state.lastRun, state.nextRun, state.running, state.lastErr
	state.mu.RUnlock()

	stats.mu.Lock()
	counts := make(map[string]int64, len(stats.counts))
	for k, v := range stats.counts {
		counts[k] = v
	}
	served := make(map[string]int64, len(stats.served))
	for k, v := range stats.served {
		served[k] = v
	}
	lastPickID, lastPickAt := stats.lastID, stats.lastAt
	stats.mu.Unlock()

	// The same decision pick makes, over every enabled account.
	var cands []pluginapi.SchedulerAuthCandidate
	for id, acc := range accounts {
		if !acc.Disabled {
			cands = append(cands, pluginapi.SchedulerAuthCandidate{ID: id, Provider: claudeProvider, Priority: acc.Priority})
		}
	}
	d := decide(cands, accounts, cfg, state.checkedAll.Load(), now)
	ranked, inUse, next := d.order, d.chosen, d.next
	paces := map[string]pace{}
	cyclePoints := map[string][]point{}
	for _, rc := range ranked {
		acc := accounts[rc.id]
		if w, ok := acc.Windows[allModelsWindow]; ok && w.ResetsAt.After(now) {
			pts := history.cycle(historyKey(acc), allModelsWindow, w.ResetsAt)
			cyclePoints[rc.id] = pts
			paces[rc.id] = paceFor(pts, w, now)
		}
	}

	reload := 60
	if running || notice != "" {
		reload = 4
	}

	// Sticky header.
	b.WriteString(`<header class="bar"><div class="bar-inner"><div class="brand"><span class="logo" aria-hidden="true"></span><div><h1>` + pluginTitle + `</h1><div class="sub">`)
	switch {
	case running:
		b.WriteString(`Checking usage…`)
	case lastRun.IsZero():
		b.WriteString(`First check pending`)
	default:
		fmt.Fprintf(b, `Updated %s`, agoTag(lastRun, now))
		if !nextRun.IsZero() && nextRun.After(now) {
			fmt.Fprintf(b, ` · next %s`, inTag(nextRun, now))
		}
	}
	fmt.Fprintf(b, ` · every %s, plus live updates from responses</div></div></div>`, humanDuration(cfg.interval()))
	b.WriteString(`<div class="actions">`)
	b.WriteString(`<a id="refresh" class="btn refresh" href="status?action=refresh"><span class="dot" aria-hidden="true"></span>Refresh now</a></div>`)
	b.WriteString(`</div></header>`)

	if notice != "" {
		fmt.Fprintf(b, `<p class="notice">%s</p>`, html.EscapeString(notice))
	}
	if lastErr != "" {
		fmt.Fprintf(b, `<p class="notice bad">%s<span>Last check failed: %s</span></p>`, alertIcon, html.EscapeString(lastErr))
	}
	for _, rc := range ranked {
		if acc := accounts[rc.id]; acc.LoginExpired {
			fmt.Fprintf(b, `<section class="notice bad login" aria-label="Login expired">%s<span><b>Login expired: %s.</b> <a id="%s" href="%s" data-panel="%s" target="_top">Log in again</a> to keep using it.</span></section>`,
				alertIcon, html.EscapeString(acc.displayName()), elementID("login", acc.displayName()), panelLoginURL, panelLoginRoute)
		}
	}
	renderTabs(b)
	openView(b, "overview", false)
	// Quota about to go unused. The account in use carries its warning in the hero instead.
	for i, rc := range ranked {
		if i == inUse {
			continue
		}
		acc := accounts[rc.id]
		left, projected, ok := unusedSoon(acc, paces[rc.id], now)
		if !ok {
			continue
		}
		fmt.Fprintf(b, `<p class="notice unused">%s<span><b>%s:</b> %s, and it resets %s.</span></p>`,
			hourglassIcon, html.EscapeString(acc.displayName()), unusedAmount(left, projected), inTag(acc.Windows[allModelsWindow].ResetsAt, now))
	}
	if cfg.Shadow {
		b.WriteString(`<p class="notice shadow"><span><b>Watch only.</b> Requests use the normal routing. The page shows which account this plugin would pick, so you can compare before turning it on.</span></p>`)
	}

	// Hero: the account in use, i.e. the one the scheduler picks for every request right now.
	b.WriteString(`<div class="hero-wrap"><section class="hero" aria-labelledby="inuse-title">`)
	if inUse >= 0 {
		top := ranked[inUse]
		acc := accounts[top.id]
		weekly := acc.Windows[allModelsWindow]
		b.WriteString(bubbleHTML(weekly.Utilization, 120))
		status := "In use"
		if cfg.Shadow {
			status = "Would pick"
		}
		fmt.Fprintf(b, `<div><div class="hero-title"><h2 id="inuse-title">%s</h2><span class="pill ok">%s</span></div>`, html.EscapeString(acc.displayName()), status)
		fmt.Fprintf(b, `<p>Weekly limit resets %s · %s</p>`,
			inTag(weekly.ResetsAt, now),
			dateTag(weekly.ResetsAt))
		b.WriteString(`<div class="chips">`)
		fmt.Fprintf(b, `<span class="chip">Weekly %s used</span>`, shownPct(weekly.Utilization))
		if fh, ok := acc.Windows[fiveHourWindow]; ok {
			fmt.Fprintf(b, `<span class="chip">5-hour %s used</span>`, shownPct(fh.Utilization))
		}
		left, projected, unused := unusedSoon(acc, paces[top.id], now)
		if headline, _ := paceSummary(paces[top.id], now); headline != "" && !unused {
			fmt.Fprintf(b, `<span class="chip">%s</span>`, html.EscapeString(headline))
		}
		b.WriteString(`</div>`)
		if unused {
			first := "Requests go to it first."
			if cfg.Shadow {
				first = "This plugin would send requests to it first."
			}
			amount := unusedAmount(left, projected)
			fmt.Fprintf(b, `<p class="hero-warn">%s<span>%s. %s</span></p>`, hourglassIcon, strings.ToUpper(amount[:1])+amount[1:], first)
		}
		b.WriteString(`</div>`)
	} else {
		b.WriteString(bubbleHTML(0, 120))
		title, text := "No data yet", "Until reset times arrive, requests use the normal routing strategy."
		switch d.wait {
		case waitNoAccounts:
			title, text = "No accounts yet", "Add a Claude account on the Auth Files page."
		case waitFirstCheck:
			title, text = "Checking accounts", "Until every account has been checked once, requests use the normal routing strategy."
		case waitAllPaused:
			title, text = "Every account is cooling down", "The proxy is holding all accounts back. Requests can go out again when a cooldown ends."
		case waitLoginExpired:
			title, text = "Login expired", "Every available account needs a new login. Until then requests use the normal routing strategy."
		}
		fmt.Fprintf(b, `<div><div class="hero-title"><h2 id="inuse-title">%s</h2><span class="pill idle">Waiting</span></div><p>%s</p></div>`, title, text)
	}
	b.WriteString(`</section></div>`)

	// Order table.
	b.WriteString(`<div class="table-wrap" id="order" tabindex="0" role="region" aria-labelledby="order-caption"><table>`)
	b.WriteString(`<caption id="order-caption">Pick order · soonest weekly reset first</caption>`)
	picksHead := "Picks"
	if cfg.Shadow {
		picksHead = "Would pick"
	}
	fmt.Fprintf(b, `<thead><tr><th scope="col">Account</th><th scope="col">Weekly reset</th><th scope="col">Weekly used</th><th scope="col">5-hour used</th><th scope="col">%s</th><th scope="col">Status</th></tr></thead><tbody>`, picksHead)
	if len(ranked) == 0 {
		b.WriteString(`<tr style="--i:0"><th scope="row" colspan="6">No enabled Claude accounts found yet.</th></tr>`)
	}
	for i, rc := range ranked {
		acc := accounts[rc.id]
		label := acc.displayName()
		cls := ""
		if i == inUse && !rc.exhausted {
			cls = ` class="is-inuse"`
		}
		fmt.Fprintf(b, `<tr%s style="--i:%d">`, cls, i)
		fmt.Fprintf(b, `<th scope="row"><span class="acct"><span class="rank"><span class="sr-only">Rank </span>%d</span><span><span class="name">%s</span><span class="meta">priority %d</span></span></span></th>`,
			i+1, breakableLabel(label), acc.Priority)

		weekly, hasWeekly := acc.Windows[allModelsWindow]
		if hasWeekly && !weekly.ResetsAt.IsZero() {
			fmt.Fprintf(b, `<td data-label="Weekly reset"><span><span class="pct">%s</span><span class="meta">%s</span></span></td>`,
				inTag(weekly.ResetsAt, now),
				dateTag(weekly.ResetsAt))
		} else {
			b.WriteString(`<td data-label="Weekly reset"><span class="meta">unknown</span></td>`)
		}

		if hasWeekly {
			fmt.Fprintf(b, `<td data-label="Weekly used"><span class="gauge">%s<span class="pct">%s</span></span></td>`, bubbleHTML(weekly.Utilization, 0), shownPct(weekly.Utilization))
		} else {
			b.WriteString(`<td data-label="Weekly used"><span class="meta">–</span></td>`)
		}

		if fh, ok := acc.Windows[fiveHourWindow]; ok {
			reset := ""
			if fh.ResetsAt.After(now) {
				reset = `<span class="meta">resets ` + inTag(fh.ResetsAt, now) + `</span>`
			}
			fmt.Fprintf(b, `<td data-label="5-hour used"><span><span class="pct">%s</span><progress class="%s" max="100" value="%.0f" aria-label="5-hour usage, %s"></progress>%s</span></td>`,
				shownPct(fh.Utilization), toneClass(fh.Utilization), math.Max(0, math.Min(100, fh.Utilization)), html.EscapeString(label), reset)
		} else {
			b.WriteString(`<td data-label="5-hour used"><span class="meta">–</span></td>`)
		}

		pickNote := ""
		if rc.id == lastPickID && !lastPickAt.IsZero() {
			pickNote = `<span class="meta">last ` + agoTag(lastPickAt, now) + `</span>`
		}
		fmt.Fprintf(b, `<td data-label="%s"><span><span class="num">%d</span><span class="meta">%d sent</span>%s</span></td>`, picksHead, counts[rc.id], served[rc.id], pickNote)

		// Just the status word; any detail is in its tooltip.
		pill := func(class, label, tip string) {
			fmt.Fprintf(b, `<span class="pill %s" title="%s">%s</span>`, class, html.EscapeString(tip), label)
		}
		b.WriteString(`<td data-label="Status"><span>`)
		switch {
		case acc.LoginExpired:
			pill("bad", "Login expired", "Use the Log in again link at the top of the page.")
		case acc.Problem == problemRenewing:
			pill("idle", "Renewing login", "Waiting for a new login token. Checking again soon.")
		case acc.failureShown():
			pill("bad", "Check failed", "Couldn't read usage: "+acc.Error)
		case acc.paused(now) && acc.exhausted(now):
			pill("warn", "Limit reached", "No requests until the limit resets.")
		case acc.paused(now):
			tip := "Paused after a rate limit."
			if acc.RetryAfter.After(now) {
				tip = "Paused after a rate limit, back in " + humanDuration(acc.RetryAfter.Sub(now)) + "."
			}
			pill("warn", "Paused", tip)
		case rc.exhausted && i == inUse:
			pill("warn", "Limit reached", "Still used, because no account has room.")
		case rc.exhausted:
			pill("warn", "Limit reached", "Used last until it resets.")
		case !rc.hasReset:
			pill("idle", "No data yet", "No usage data yet.")
		case i == inUse && cfg.Shadow:
			pill("ok", "Would pick", "Watch-only mode: requests use the normal routing.")
		case i == inUse:
			pill("ok", "In use", "Requests go to this account.")
		case i == next:
			pill("next", "Next", "Takes over when this one can't be used.")
		default:
			pill("idle", "Standby", "Waiting its turn.")
		}
		b.WriteString(`</span></td></tr>`)
	}
	b.WriteString(`</tbody></table></div>`)

	renderCosts(b, now)
	closeView(b, "overview")

	// Weekly usage charts, in pick order.
	var charts strings.Builder
	for _, rc := range ranked {
		acc := accounts[rc.id]
		w, ok := acc.Windows[allModelsWindow]
		if !ok || !w.ResetsAt.After(now) || acc.LoginExpired {
			continue
		}
		label := acc.displayName()
		headline, detail := paceSummary(paces[rc.id], now)
		if headline == "" {
			headline = fmt.Sprintf("%.0f%% used", w.Utilization)
		}
		fmt.Fprintf(&charts, `<figure class="chart-card"><figcaption><span class="name">%s</span><span class="meta">%s · resets %s</span><span class="meta">%s</span></figcaption>%s</figure>`,
			breakableLabel(label), html.EscapeString(headline), dateTag(w.ResetsAt), html.EscapeString(detail),
			renderChart(chartInput{Label: label, Window: w, Points: cyclePoints[rc.id], Pace: paces[rc.id], Now: now}))
	}
	openView(b, "this-week", true)
	b.WriteString(`<section class="weeks" aria-labelledby="weeks-title"><h2 id="weeks-title">This week</h2>`)
	if charts.Len() > 0 {
		b.WriteString(`<p>Solid line: measured usage. Dashed line: the same pace continued to the reset. The pink bracket is what would be left unused.</p>`)
		b.WriteString(`<div class="charts">` + charts.String() + `</div>`)
	} else {
		b.WriteString(`<p>No weekly usage to chart yet. A chart appears for each account once it has a weekly reset time and readings from this week.</p>`)
	}
	b.WriteString(`</section>`)
	closeView(b, "this-week")

	return reload
}

// pageStart writes the head and everything before #app's content. The page script swaps
// only #app on each update, so what is outside it is the same for the shell and the data page.
func pageStart(b *bytes.Buffer, reload int) {
	fmt.Fprintf(b, `<!doctype html><html lang="en" data-reload="%d"><head><meta charset="utf-8">`, reload)
	b.WriteString(`<meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark">`)
	b.WriteString(`<title>` + pluginTitle + `</title><script>` + themeJS + `</script><style>` + pageStyles + `</style></head><body>`)
	b.WriteString(`<div class="blobs" aria-hidden="true"><i></i><i></i><i></i><i></i><i></i></div>`)
	b.WriteString(`<div id="live" class="sr-only" role="status" aria-live="polite"></div>`)
	b.WriteString(`<main id="app">`)
}

// pageEnd closes #app and writes the info popover and the scripts. Like the shell, it must
// not carry account data or anything else private: it is served without authentication.
func pageEnd(b *bytes.Buffer) {
	b.WriteString(`</main>`)
	// The About tab sits outside #app, so the in-place refresh never closes an open topic or
	// clears the update check's answer. Its tab button is in #app; the script shows this view.
	b.WriteString(`<div class="view about-view" id="view-about" role="tabpanel" aria-labelledby="tab-about" data-view="about" hidden>`)
	b.WriteString(`<section aria-labelledby="about-title"><h2 id="about-title">How it works</h2><div class="topics">`)
	topic := func(title, text string) {
		b.WriteString(`<details class="topic"><summary>` + title + chevronIcon + `</summary><p>` + text + `</p></details>`)
	}
	topic("How it picks", `The proxy offers only accounts it considers usable; rate-limited, cooling-down and disabled accounts are already left out. Of those, the one whose weekly limit resets soonest wins. Accounts at a full limit go last, and accounts with an expired login after them.`)
	topic("When it calls Anthropic", `Only on the timer, shortly after a stored reset passes, every 2 minutes for a while after a failed check, when the check interval changes, or when you press Refresh (at most once a minute). Picking an account never makes a network call. Between checks, the usage shown with every Claude response keeps the numbers current.`)
	topic("Cooldowns", `When Anthropic refuses a request with a rate limit, the proxy holds that account back for a while. This page shows it as Limit reached if its weekly or 5-hour limit is full and as Paused otherwise, after the accounts that can take requests, until the proxy offers it again. The plugin leaves that alone, even if the usage figures still show room. Only when a limit that was full is reset early does it clear the cooldown.`)
	topic("API value", `Each served request reports its tokens. The page prices them with the Claude API list prices built into this version, per model, as if the requests had been paid for with an API key. Cache writes are priced for the 5-minute or 1-hour cache, whichever they used; CLIProxyAPI versions before 8.1 do not say, and then the 5-minute rate is used. Fast mode is not detected. Only requests sent through this proxy are counted, from when this version was installed.`)
	topic("Caching", `The cache hit rate is the share of input tokens read from the prompt cache instead of being processed again. The cost without caching prices every cache read and write as normal input, with the same output. Models without a known price are left out of both. It is an estimate.`)
	topic("History", `Readings are kept for `+fmt.Sprintf("%.0f", historyRetention.Hours()/24)+` days. Picks and sent counts start at zero when the proxy starts.`)
	b.WriteString(`</div></section>`)
	b.WriteString(`<section class="about-settings" aria-labelledby="plugin-title"><h2 id="plugin-title">This plugin</h2>`)
	b.WriteString(`<div class="update-row"><button type="button" id="update-check" class="btn ghost" data-plugin="` + pluginName + `" data-version="` + pluginVersion + `">Check for updates</button>`)
	b.WriteString(`<span id="update-status" class="meta" role="status">Version ` + pluginVersion + ` installed.</span></div>`)
	// switch is native in Safari; role="switch" plus our own styling covers other browsers.
	b.WriteString(`<label class="setting"><span>Background motion<span class="meta" id="motion-note">Also off when your system reduces motion.</span></span><input id="motion" type="checkbox" switch role="switch" checked aria-describedby="motion-note"></label>`)
	b.WriteString(`<p class="meta">To change its settings, open the <a href="/management.html#/plugins" data-panel="#/plugins" target="_top">Plugins page</a> and choose Edit config under Installed.</p>`)
	b.WriteString(`</section></div><!-- /view-about -->`)
	b.WriteString(`<script>` + chartJS + pageJS + `</script></body></html>`)
}

// renderShell is the page served at the resource address, which is not authenticated. It
// carries no account data: its script loads the page from dataPath with the management key.
func renderShell() []byte {
	var b bytes.Buffer
	pageStart(&b, 60)
	b.WriteString(`<header class="bar"><div class="bar-inner"><div class="brand"><span class="logo" aria-hidden="true"></span><div><h1>` + pluginTitle + `</h1><div class="sub" id="shell-status">Loading…</div></div></div></div></header>`)
	b.WriteString(`<form id="keyform" class="notice keyform" hidden><label for="key">Management key</label><input id="key" type="password" autocomplete="current-password" required><button class="btn" type="submit">Show accounts</button></form>`)
	b.WriteString(`<noscript><p class="notice">This page needs JavaScript.</p></noscript>`)
	pageEnd(&b)
	return b.Bytes()
}

// unusedAmount says how much of an account's weekly limit is, or would be, left unused.
func unusedAmount(left float64, projected bool) string {
	if projected {
		return fmt.Sprintf("about %.0f%% of its weekly limit would go unused at the current pace", left)
	}
	return fmt.Sprintf("%.0f%% of its weekly limit is still unused", left)
}

// shownPct writes a usage figure for the page. Anthropic reports a little over 100 when
// requests already running finish after the limit filled; the limit is simply full then.
// It rounds down, so 100% means full and 99.6 is not shown as a full limit.
func shownPct(v float64) string {
	return fmt.Sprintf("%.0f%%", math.Floor(math.Max(0, math.Min(100, v))))
}

func humanDuration(d time.Duration) string {
	if d < 0 {
		d = -d
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	default:
		days := int(d.Hours()) / 24
		return fmt.Sprintf("%dd %dh", days, int(d.Hours())%24)
	}
}

// The status page's views. Overview and This week are in #app; About is outside it.
var pageTabs = []struct{ key, label string }{
	{"overview", "Overview"}, {"this-week", "This week"}, {"about", "About"},
}

// renderTabs writes the tab bar. The script picks the remembered tab after each update; the
// server always starts on Overview.
func renderTabs(b *bytes.Buffer) {
	b.WriteString(`<div class="tabs" role="tablist" aria-label="Views">`)
	for i, t := range pageTabs {
		selected, tabindex := "false", "-1"
		if i == 0 {
			selected, tabindex = "true", "0"
		}
		fmt.Fprintf(b, `<button type="button" id="tab-%s" role="tab" data-tab="%s" aria-controls="view-%s" aria-selected="%s" tabindex="%s">%s</button>`,
			t.key, t.key, t.key, selected, tabindex, t.label)
	}
	b.WriteString(`</div>`)
}

func openView(b *bytes.Buffer, key string, hidden bool) {
	attr := ""
	if hidden {
		attr = " hidden"
	}
	fmt.Fprintf(b, `<div class="view" id="view-%s" role="tabpanel" aria-labelledby="tab-%s" data-view="%s"%s>`, key, key, key, attr)
}

func closeView(b *bytes.Buffer, key string) {
	b.WriteString(`</div><!-- /view-` + key + ` -->`)
}

// chevronIcon marks a disclosure; CSS turns it when the disclosure opens.
const chevronIcon = `<svg class="chev" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m9 6 6 6-6 6"/></svg>`
