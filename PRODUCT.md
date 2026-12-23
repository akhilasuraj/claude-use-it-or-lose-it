# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

A developer running CLIProxyAPI on their own machine with several Claude Pro or Max subscriptions logged in. They want each account's weekly quota used before it resets instead of wasted, and they open the plugin's status page now and then to see which account is in use, why, and when limits reset.

## Product Purpose

Use It or Lose It is a CLIProxyAPI scheduler plugin. It sends each Claude request to the account whose weekly limit resets soonest, so quota that is about to expire gets used first. Full accounts go last, expired logins after them, and accounts the proxy is cooling down are never picked. Success means no weekly quota goes unused when another account could have waited, without the user having to think about which account to use.

The status page also shows usage history with a pace forecast, warnings when quota would go unused, and the API value: what the requests sent through the proxy would have cost at Claude API list prices, with the cache hit rate and what prompt caching saved.

## Positioning

The only routing rule is "soonest weekly reset first", driven by live usage from Anthropic's response headers plus periodic checks of the usage endpoint. It is a plugin inside the user's own proxy, available from the official CLIProxyAPI plugin store, not a hosted service.

## Operating Context

- Installed and updated from the official CLIProxyAPI plugin store (Plugins → Store in the management panel); settings live on the panel's Plugins page.
- The status page is served by the plugin and shown in an iframe inside the official management panel. Account data loads only with the management key.
- The public website is a GitHub Pages site (`docs/`) that explains the plugin and how to install it.
- Users run Claude Code or other clients through the proxy; the page is checked occasionally, often while an account is near or at its limit.

## Capabilities and Constraints

- Picks only among accounts the proxy offers; never makes network calls while picking.
- Usage comes from rate-limit headers on every response, plus a timed check of `https://api.anthropic.com/api/oauth/usage` (undocumented; may change).
- A refusal at a full limit keeps that limit at 100% until it resets; cooldowns are cleared only when a full limit was reset early.
- API value is an estimate: cache writes priced at the 5-minute rate, fast mode and batch discounts not detected, only requests through this proxy counted.
- Files on disk: `history.json`, `api-cost.json`, `instance.json` (and `phone.json` with phone access on) in the user config folder.
- Phone access (off by default): the plugin's own web server on port 8318 serves a read-only phone page on the local network, opened from a QR code on the status page and guarded by a replaceable phone token, never the management key.
- Terms used in the UI: In use, Next, Standby, Paused, Limit reached, No data yet, Renewing login, Check failed, Login expired; "weekly limit", "5-hour limit", "API value".

## Brand Commitments

- Name: Use It or Lose It. MIT licensed, open source on GitHub (akhilasuraj/claude-use-it-or-lose-it).
- The status page must fit the CLIProxyAPI management panel: follow the panel's theme, work at phone width, and make no outside requests.
- Plain, honest copy: short sentences that say what the plugin does and its limits (for example, that the API value is an estimate).

## Evidence on Hand

- Screenshots of the status page with demo data: `docs/assets/screenshot-light.*`, `docs/assets/screenshot-dark.*`.
- Logo: `docs/favicon.svg` (also embedded in `logo.go`).
- README and the site's FAQ.
- A Medium article draft lives outside this repo (`../article/medium-article.md`); its link is not published yet.
- No testimonials, user counts, benchmarks or savings figures exist. Do not invent them.

## Product Principles

1. Use quota before it's lost, without making the user choose accounts.
2. Never get in the proxy's way: when data is missing or uncertain, fall back to the proxy's normal routing.
3. Show the truth, including limits: real numbers, clear reasons for each state, estimates labelled as estimates.
4. Privacy first: no telemetry, no outside calls except Anthropic's usage endpoint with each account's own token, account data only with the management key or, on the phone page, the phone token.
5. Never show real account e-mails publicly; all public screenshots and examples use demo data.
