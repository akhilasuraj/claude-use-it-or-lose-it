# Use It or Lose It

A [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) scheduler plugin for Claude accounts. It sends each request to the account whose weekly limit resets soonest, so quota that is about to expire is used before it's gone. Its status page also shows what your subscription usage would have cost at Claude API prices, over the last 7 or 30 days.

## Why

Every Claude Pro or Max account has a weekly limit that resets at its own time. Whatever an account hasn't used by then is lost. CLIProxyAPI's built-in routing (round-robin, fill-first or priorities) doesn't know about reset times. It can keep sending requests to an account with days left while another one is about to reset with quota unused.

A fixed priority doesn't solve this, because the right order changes every time an account resets. Say account B resets first, so you give it the top priority. B runs out and requests move to A, which is correct. Then B resets. It now has a full week ahead and should be used last. But it still has the top priority, so requests go straight back to it, and A's remaining quota expires.

This plugin works out the order again for every request, from each account's real reset time and usage.

## How it picks

CLIProxyAPI gives the plugin the accounts it considers usable for the request: enabled, supporting the model, and not cooling down after a rate limit. Accounts from every priority level are included. The plugin sorts them by these rules, in this order:

1. **Expired logins last.** An account whose login has expired can't serve requests.
2. **Full accounts next to last.** An account is full when its 5-hour or weekly limit is at 100% and hasn't reset yet, or when Anthropic has just refused a request on that limit. You can turn this rule off.
3. **Accounts with usage data before accounts without.**
4. **Soonest weekly reset first.**
5. **Higher CLIProxyAPI priority first.** Priority only breaks ties.
6. **Account ID**, as the last tie-breaker.

It then sends the request to the first account. When an account resets, its next reset is a week away, so it moves to the back by itself.

The plugin leaves the choice to CLIProxyAPI's normal routing when:

- any account offered for the request isn't a Claude account (for example, a request that could also go to another provider), or
- the first account after sorting has no usage data. This happens right after startup, and when every account with data is full while some account without data is still offered.

While the plugin makes the choice, your `routing.strategy` setting and account priorities don't decide the order. If every account is full, the plugin still picks one: the full account whose weekly limit resets soonest.

## Where the usage data comes from

- **Timed checks.** Every 30 minutes by default, the plugin asks Anthropic's usage endpoint for each Claude account's 5-hour and weekly usage. It uses the login CLIProxyAPI already holds for that account. It also checks about 2 minutes after a known reset time passes, because the order changes then.
- **Live updates.** Every Claude response carries `anthropic-ratelimit-unified-*` headers with the 5-hour and weekly usage. The plugin reads them from each finished request, so the numbers stay current between checks without extra calls.
- **Never per request.** Picking an account only reads cached data. It never waits on the network.

When Anthropic refuses a request with a rate limit, CLIProxyAPI holds that account back (a cooldown) and offers it again later. Anthropic can do this even when the usage figures still show room, so the plugin leaves such a cooldown alone. The status page shows the account as *Paused* as soon as the refusal comes in. The one exception: if an account's readings showed a limit at 100% and a check then shows it reset early, the plugin clears the cooldown so the account can be used right away. It does this at most once every 30 minutes per account. A refusal at a full limit keeps that limit at 100% until it resets, even if the next usage check reads it slightly lower (Anthropic's usage figure can lag or round down: anything from 95% up is taken as still full), so the account isn't offered again only to be refused.

## Install

You need CLIProxyAPI v8.0.29 or newer, with at least one Claude account logged in.

### From the plugin store (recommended)

Use It or Lose It is in the official CLIProxyAPI plugin store.

Everything is done in the CLIProxyAPI management panel.

1. **Turn on plugins.** They're off by default. Open **Config Panel**, turn on **Enable Plugin System** and click **Save changes**.
2. **Install it.** Open **Plugins** and switch to the **Store** tab. Find **Use It or Lose It** and click **Install**. The panel shows the warning it shows for every plugin not published by the CLIProxyAPI team: tick **I want to install this plugin** and **I have read and understand these risks**, type `akhilasuraj/claude-use-it-or-lose-it` and click **Install this plugin**. The store downloads the build for your system, checks it against the release's `checksums.txt` and turns the plugin on. No restart is needed.
3. **Open the status page.** Choose **Use It or Lose It** under **Plugins** in the panel's menu. The defaults work as they are. To change a setting, open **Plugins**, find the plugin on the **Installed** tab and click **Edit config** (or see [Settings](#settings) for `config.yaml`).

When a new version is released, the **Store** tab shows an **Update** button. Updates aren't installed automatically. CLIProxyAPI checks for new releases at most once an hour, so the button can take up to an hour to appear. To check now, open the plugin's status page, go to the **About** tab and choose **Check for updates**: it asks the store to look right away, and if there's a newer version the page says so and links to the store, where **Update** now shows.

After an update, CLIProxyAPI keeps the previous version loaded in the background until it restarts. From version 1.3.3 on, an older copy notices the newer one and stops its usage checks, so only the newest version checks usage, writes files or clears cooldowns. Versions before 1.3.3 don't do this, so restart CLIProxyAPI once after updating from one of them. Each version is saved under its own file name, such as `claude-use-it-or-lose-it-v1.2.2.dll`, so CLIProxyAPI switches to it without a restart. You can delete older versions from the plugins folder afterwards.

If you installed the plugin by hand before, delete that copy from your plugins folder, so only one copy is left.

### By hand

1. Download `claude-use-it-or-lose-it_<version>_<os>_<arch>.zip` for your platform from [Releases](https://github.com/akhilasuraj/claude-use-it-or-lose-it/releases). You can check it against `checksums.txt`.
2. Unzip it. It contains one file: `claude-use-it-or-lose-it.dll`, `.so` or `.dylib`.
3. Put that file in your plugins folder (`plugins.dir`, `plugins` by default).
4. Turn on plugins and this plugin in `config.yaml`, as shown below.

To update a manual install, replace the file and restart CLIProxyAPI. Until the restart, it keeps running the copy it already loaded.

### Settings in config.yaml

```yaml
plugins:
  enabled: true
  configs:
    claude-use-it-or-lose-it:
      enabled: true
      "Check usage every (minutes)": 30
      "Move full accounts to the bottom": true
      "Watch only, do not change routing": false
      "Folder for usage history": ""
      "Phone access on your network": false
      "Phone access port": 8318
```

Every setting is optional. You can also change them on the Plugins page of the management panel. The setting names are long because the panel shows them as labels.

## Settings

| Setting | Values | Default | What it does |
|---|---|---|---|
| `Check usage every (minutes)` | integer, at least 5 | `30` | How often usage is checked with Anthropic. Lower values aren't needed in normal use, because live updates fill the gaps. |
| `Move full accounts to the bottom` | on or off | `true` | Accounts at 100% of their 5-hour or weekly limit are tried last. |
| `Watch only, do not change routing` | on or off | `false` | The plugin works out its pick and shows it on the status page, but requests keep using the normal routing. |
| `Folder for usage history` | path | empty | Where `history.json` and `api-cost.json` are kept. If empty, a `claude-use-it-or-lose-it` folder in your user config folder is used (`%APPDATA%` on Windows, `~/Library/Application Support` on macOS, `~/.config` on Linux). In Docker, point it at a mounted volume. |
| `Phone access on your network` | on or off | `false` | Serves a read-only stats page for phones on the same network as this PC, on its own port. See [On your phone](#on-your-phone). |
| `Phone access port` | integer, 1024 to 65535 | `8318` | The port of the phone page. |

The weekly limit used is the one that applies across all models. Claude plans no longer have separate Opus or Sonnet weekly limits. The Fable limit on Max and Ultra plans is a share of the all-models weekly limit, not extra quota, and the plugin doesn't track it separately. Versions before 1.1.0 had a `Weekly limit to order by` setting. If your `config.yaml` still has it, it's ignored.

On/off settings accept `true`/`false`, `yes`/`no`, `on`/`off` or `1`/`0`. An unclear value keeps the default. Older snake_case keys (`refresh_interval_minutes`, `deprioritize_exhausted`) are still accepted.

## Status page

In the management panel, choose **Use It or Lose It** from the plugin menu. The page follows the panel's light and dark themes, works at phone width, and updates in place every minute.

The account data is served only to requests that carry the management key. If the panel remembers your key, the page uses it; otherwise it asks for the key once per browser tab. Opening the page's address without the key shows only an empty page with the key form, so anyone who can reach the proxy's port can't see your accounts.

The page has four tabs: **Overview**, **This week**, **Phone** and **About**. It remembers the tab you were on. Login problems, a failed check and an available update show above the tabs, whichever tab is open.

**Overview** shows:

- the account in use now, or the account it would pick in watch-only mode. Until a refresh has checked every account once after CLIProxyAPI starts, it shows *Checking accounts* and requests use the normal routing. An account CLIProxyAPI is cooling down is never shown as in use, because the proxy doesn't offer it. It's listed as *Paused* after the accounts that can take requests, and moves back to its place when the cooldown ends. The page learns about a cooldown from the refused request itself, and about its end from the next pick, so it doesn't wait for the next usage check;
- a warning when an account's weekly limit resets within a day and at least 10% of it would go unused at the current pace (or, before the pace is known, 10% is still left);
- the pick order, with each account's weekly reset, weekly and 5-hour usage, and its state: *In use*, *Next*, *Standby*, *Paused*, *Limit reached*, *No data yet*, *Renewing login*, *Check failed* or *Login expired*. Dates are shown in your browser's time zone;
- for each account, how many requests the plugin picked it for and how many were actually sent with it (both counts start at zero when CLIProxyAPI starts);
- **API value**: what the requests sent through this proxy would have cost at Claude API list prices, over the last 7 or 30 days (switch between them; the page remembers your choice). It shows the total, split into input, output, cache writes and cache reads, and a total per model. **Show per account** opens a card per account, and the page remembers whether you left it open. Under the total are your cache hit rate, how much prompt caching saved, and what the same requests would have cost without it. See [How API value is worked out](#how-api-value-is-worked-out).

**This week** has a chart of this week's usage for each account, with the current pace drawn on to the reset. It shows when the account would run out at that pace, or how much of its weekly limit would go unused. The pace needs readings from the last day that span at least 2 hours.

**Phone** has the QR code for [your phone](#on-your-phone).

**About** explains how the plugin picks, when it calls Anthropic, cooldowns, API value and history, each a line you can open. It also has **Check for updates**, the background motion switch, and a link to the plugin's settings.

The **Refresh now** button in the header checks usage at most once a minute.

![Status page, light theme](docs/assets/screenshot-light.png)
![Status page, dark theme](docs/assets/screenshot-dark.png)

### How API value is worked out

Each finished request reports its model and token counts: input, output (thinking included), cache reads and cache writes. The plugin adds them up per account, model and hour, and the page prices them with the [Claude API list prices](https://platform.claude.com/docs/en/about-claude/pricing) built into the plugin. It works out what an API key would have been billed for the same requests, the same way tools like ccusage do from Claude Code's logs.

- Only requests sent through this proxy are counted, and only from when version 1.3.0 was installed. Until a period is fully covered, the page says when counting started.
- Cache writes are priced at the 5-minute rate. Usage records don't say whether a request asked for the 1-hour cache, which costs more, so the figure can be slightly low.
- Fast mode, the US-only inference surcharge and batch discounts aren't detected; standard prices are used.
- Claude Haiku 5.5 requests with prompts over 100,000 tokens are priced at its higher long-prompt rates.
- A model the plugin has no price for is listed with its token count and left out of the total. A later version adds its price, and the tokens already counted are then priced too.
- **Cache hit rate** is the share of input tokens read from the cache: cache reads ÷ (cache reads + cache writes + uncached input). It counts tokens, not requests.
- **Without caching** prices every cache read and cache write as normal input; output stays the same. Cache writes cost more than normal input, so caching that is rarely read back can cost more than it saves, and the page then shows the extra instead. If your client uses the 1-hour cache, real savings are a little lower than shown. Models without a price are left out of the hit rate and the savings.
- Failed requests aren't counted. Tallies older than 31 days are removed.

## On your phone

You can check your stats on a phone on the same network (the same Wi-Fi, for example) as the PC that runs CLIProxyAPI:

1. On the Plugins page, under **Installed**, choose **Edit config** for this plugin, turn on **Phone access on your network** and save.
2. On the status page's **Phone** tab, **On your phone** now shows a QR code. Scan it with your phone's camera.

The phone page shows the account in use with its reset times, the warnings, the pick order and the API value. It updates every minute while it's open, and you can add it to your home screen; after that you don't need the QR code again. Away from your network it shows the last stats it loaded, and when they're from.

How it works and what it exposes:

- **Its own port.** The plugin starts a small web server on port 8318 that serves only the phone page. CLIProxyAPI's own settings don't change: its API and management panel stay reachable only as you've configured them.
- **A phone link, not your management key.** The QR code holds a link with a random code. Only the status page shows it, and the status page needs your management key. Without the code the phone page shows nothing. **New phone link** replaces the code, and phones with the old link stop working until they scan the new one.
- **Local network only, no encryption.** The page uses plain HTTP, like most devices on a home network. Anyone on the same network could read the stats as they travel, so on a shared or office network, think about whether that's fine. Nothing is reachable from outside your network unless you forward the port on your router, which you shouldn't do.
- **Firewall.** Other devices must be allowed to reach the port. Usually there's nothing to do: the phone page runs inside CLIProxyAPI, so if Windows already allowed CLIProxyAPI on the network, the phone page is allowed too. Otherwise Windows asks the first time; click **Allow**. If Windows Firewall would still block it, the status page says so and shows an **Allow in Windows Firewall** button. Click it, then click **Yes** when Windows asks for permission. The rule it adds lets only devices on your local network reach the port. Prefer to do it yourself? In an administrator PowerShell:

  ```powershell
  New-NetFirewallRule -DisplayName "Use It or Lose It phone page" -Direction Inbound -Protocol TCP -LocalPort 8318 -RemoteAddress LocalSubnet -Action Allow
  ```

  On macOS, allow incoming connections for CLIProxyAPI if asked. Desktop Linux usually needs nothing; with ufw, run `sudo ufw allow 8318/tcp`. In Docker, also publish the port (`-p 8318:8318`).
- **The PC's address can change** when your router hands out a new one. Then scan the QR code again; the status page always shows the current address.

## Expired logins

If an account's usage can't be read, the plugin keeps ordering it by its last readings, so a failed check doesn't reorder anything. It retries every 2 minutes, up to 8 times in a row, then goes back to the normal interval. The status page shows **Check failed** once the same failure happens twice in a row. An account is shown as **Login expired** only when:

- its credential has no access token,
- Anthropic rejects the token (HTTP 401) on two checks in a row,
- the stored token stays expired through 8 checks in a row (about 15 minutes), or
- CLIProxyAPI itself marks the credential as failing with a login or refresh error.

Right after the computer wakes from sleep, an account can show **Renewing login** for a short while. CLIProxyAPI renews tokens on its own schedule, and the plugin waits for that instead of using an expired token. As soon as a request is served with the account, any warning is cleared.

An account with an expired login can't serve requests, so it's ordered last. To fix it, use the **Log in again** link on the status page, which opens the panel's OAuth page, and log in to the account there.

## Good to know

- **Don't run it alongside another scheduler plugin.** CLIProxyAPI asks scheduler plugins in turn, highest `priority` in `plugins.configs` first, and the first one that makes a choice wins. Pick one.
- **Claude API keys.** If you also have Claude API-key entries, the plugin has no usage data for them. It ranks them after the logged-in accounts, so they're only used through the normal routing, when no logged-in account with data is available.
- **The usage endpoint isn't a public API.** Anthropic doesn't document it, and if Anthropic changes it, the timed checks fail. Live updates from response headers keep working, and when there's no data, routing falls back to normal.
- **Counts are in memory.** Pick and sent counts reset when CLIProxyAPI restarts. The usage history in `history.json` and the API value tallies in `api-cost.json` are kept.

## Permissions and privacy

The plugin uses these CLIProxyAPI host calls:

| Call | Why |
|---|---|
| `host.auth.list` | Finds the Claude accounts and reads their priority, status and e-mail address. |
| `host.auth.get` | Reads a Claude credential. Only the access token and its expiry time are used, and only to call Anthropic's usage endpoint. |
| Usage records | Reads the provider, account, model, token counts and response headers of each finished request, to pick up the rate-limit headers and add up the API value. |
| `host.routing.reset_cooldown` | Clears the cooldown on an account whose full limit was reset early. |
| `host.log` | Writes its own lines to the CLIProxyAPI log. |

**Network:** the only outside request is `GET https://api.anthropic.com/api/oauth/usage`, sent with each account's own token. There's no telemetry, and nothing is sent anywhere else. With phone access on, the plugin also accepts connections on its phone port (8318) from your local network; see [On your phone](#on-your-phone). The status page also asks your own CLIProxyAPI's plugin store list (with the management key you already use) whether a newer version exists; **Check for updates** makes CLIProxyAPI look up the latest releases on GitHub, as its Store page does.

**Disk:** it writes three files, four with phone access on. `history.json` stores, for each account, the e-mail address, usage percentages, reset times and timestamps, with one reading per account for each 10-minute slot (two in the slot where a weekly limit resets). Readings older than 15 days are removed. `api-cost.json` stores, for each account, model and hour, the number of requests and their token counts, never their content. Tallies older than 31 days are removed. `instance.json` holds the process ID, version and a random ID of the plugin copy that's running (see the update note above). `phone.json` holds the code in the phone link.

## Compatibility

- CLIProxyAPI v8.0.29 or newer. The plugin is built against the v8.0.29 SDK.
- Claude Pro and Max accounts logged in through OAuth.
- Windows, Linux and macOS, on amd64 and arm64.

## Build from source

You need Go (see `go.mod`) and a C compiler, because the plugin is a cgo shared library.

```sh
go test ./...
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -ldflags "-s -w" -o build/claude-use-it-or-lose-it.so .
```

Use `.dll` on Windows and `.dylib` on macOS. Copy only the library into your plugins folder. You don't need the generated `.h` file.

## Uninstall

1. If you installed from the store, click **Delete** on the Plugins page. Otherwise, delete the library from your plugins folder and remove the `claude-use-it-or-lose-it` block from `plugins.configs` (or set `enabled: false`).
2. Optional: delete the history folder.

CLIProxyAPI goes back to its normal routing.

## FAQ

**Does it slow down requests?**
No. Picking only reads cached data. Usage checks run in the background.

**Can I try it without changing my routing?**
Yes. Turn on `Watch only, do not change routing` and compare its picks on the status page with what was actually sent.

**I use Claude together with other providers. What happens?**
Requests that can only go to Claude accounts are routed by the plugin. A request whose accounts include another provider is left to the normal routing.

**Is the API value what I actually pay?**
No. You pay your subscription. The API value is what the same requests would have cost with an API key, so you can see how much your plan is worth to you. It counts only requests sent through this proxy.

**Why does the same account get every request?**
Because it resets soonest. The plugin keeps using it until it's full or resets, then moves on. Staying on one account also keeps Claude's prompt cache useful within a conversation.

## License

[MIT](LICENSE) © 2026 Akhila Abesinghe
