# State Tracker

![healthchecks.io](https://healthchecks.io/badge/147529ca-6c84-4ab9-9aec-ca8965/uWxI2H-n-2.svg)

A lightweight tool that polls JSON APIs, HTML pages or XML feeds, extracts named fields from matching items, and sends a Telegram notification when items are added, removed or changed. One run can track several completely different sites.

Works anywhere: run it locally with cron, launchd, Task Scheduler, or any other scheduler — or fork this repo and let GitHub Actions handle it for free.

Have a spare Android phone? See [Running on a Termux phone](#running-on-a-termux-phone) for setup from scratch.

## How it works

For every target in `targets.json`:

1. Fetches the `endpoint` and parses it using the target's explicit `format` (`html`, `json` or `xml`), page by page if `pagination` is set
2. Selects items with `item_path` — a [gjson](https://github.com/tidwall/gjson) path for JSON, a CSS selector for HTML, an XPath for XML — and extracts each entry in `fields`
3. Compares the extracted snapshots against the previously saved state in `state/<name>.json`
4. Sends a Telegram message listing added, removed and, with [`item_key`](#tracking-changes-item_key-and-thresholds), changed items (if any), with photos if `image_path` is set. The first run has nothing to compare with, so it sends every item as the baseline
5. Saves the new accepted state, only after every message went out (see [Safety guards](#safety-guards))

Targets run one after another. A failing target is reported to Telegram and doesn't stop the others; the run then exits with code 1.

## Configuration

### targets.json

Targets live in `targets.json` in the repo root (another path can be set with `TARGETS_FILE`). The file is required and is a JSON array:

```json
[
  {
    "name": "opera-december-concerts",
    "endpoint": "https://opera.com.ua/afisha?month=01-12-2026",
    "format": "html",
    "item_path": ".item:has(.bay a):has(.title a:matches((?i)концерт))",
    "fields": [
      { "name": "date", "path": ".date" },
      { "name": "time", "path": ".row_date b:first-of-type" },
      { "name": "title", "path": ".title a" },
      { "name": "link", "path": ".bay a@href" }
    ],
    "headers": { "Cookie": "${OPERA_COOKIE}" },
    "pagination": { "start": 0, "max_pages": 6, "page_items_path": ".right_part .title a" },
    "guard": { "confirm_runs": 2, "max_removed_ratio": 0.8 }
  }
]
```

| Field | Required | Description |
|---|---|---|
| `name` | yes | Unique, `[a-z0-9-]+`. Used in messages and as the state file name `state/<name>.json` |
| `endpoint` | yes | Absolute `http(s)` URL to poll |
| `format` | yes | Explicit parser and path syntax: `html`, `json` or `xml` (no `Content-Type` autodetection) |
| `item_path` | yes | CSS selector (HTML), XPath (XML) or gjson path (JSON) selecting each item to track |
| `fields` | yes | Ordered non-empty list of `{ "name", "path", "mode?", "threshold?" }` objects (see [Fields](#fields)) |
| `item_key` | no | List of relative paths that identify an item so edits are reported as `old → new` instead of removed + added. Required when any field sets `threshold` |
| `image_path` | no | Relative path to each item's image, to send added and changed items as photos (see [Photos in messages](#photos-in-messages)) |
| `enabled` | no | `false` keeps the target in the config but doesn't run it (see [Disabling a target](#disabling-a-target)). Default `true` |
| `headers` | no | Extra HTTP headers; override the browser defaults. Values may contain `${NAME}` secret placeholders |
| `pagination.start` | no | First page number (`>= 0`). Default `0` |
| `pagination.max_pages` | with `pagination` | Number of pages to fetch (`>= 1`), e.g. `start: 1, max_pages: 2` fetches pages 1 and 2 |
| `pagination.param` | no | Page query parameter name. Default `page` |
| `pagination.page_items_path` | no | Unfiltered document-level path matching items on a page, used only to detect empty or repeated pages. Default `item_path` |
| `guard.confirm_runs` | no | Matching full scans required to accept a suspicious result. Default `2` |
| `guard.max_removed_ratio` | no | Treat a scan as suspicious when more than this share of saved items disappears, e.g. `0.8`. Default `0` (off; only "everything gone" or an emptied field is suspicious) |

The config is decoded strictly and validated before anything is fetched. Unknown or obsolete fields (e.g. `track_path`, `track_fields`, `pagination.max`, `pagination.item_path`) and invalid values fail the run with a message listing every problem.

### Disabling a target

Set `"enabled": false` to pause a target without deleting it:

```json
{
  "name": "dynamo-tickets",
  "enabled": false,
  "endpoint": "https://fc-dynamo-kyiv.ticketsbox.com/",
  "format": "html",
  "item_path": ".card:not(.card--archive):has([data-favorite-url])",
  "fields": [
    { "name": "date", "path": "@data-date" },
    { "name": "title", "path": ".card--title" },
    { "name": "link", "path": "[data-favorite-url]@data-favorite-url" }
  ]
}
```

- A disabled target is not fetched and sends no messages. Its state file is kept.
- Its config is still validated, but its `${NAME}` secrets are not resolved, so a deleted secret doesn't fail the run.
- Once enabled again, the next run compares with the old state and reports everything that changed in between. Delete `state/<name>.json` first to start from a new baseline.

### Environment variables

| Variable | Required | Description |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | yes | Telegram bot token (from [@BotFather](https://t.me/BotFather)) |
| `TELEGRAM_CHAT_ID` | yes | Telegram chat/group ID to send notifications to |
| `TARGET_SECRETS` | no | JSON object with values for `${NAME}` placeholders (see below) |
| `TARGETS_FILE` | no | Path to the targets file. Default `targets.json` |
| `MASK_SECRETS` | no | Set to `false` to stop printing `::add-mask::` lines (see below). Default `true` |
| `HEALTHCHECKS_URL` | no | Private HTTPS ping URL. Missing or blank disables monitoring. Each completed scan pings once, including scans with target errors. |

### Secrets in headers: TARGET_SECRETS

`targets.json` is committed, so secret header values (cookies, auth tokens) are referenced as `${NAME}` placeholders:

```json
"headers": {
  "Referer": "https://opera.com.ua/",
  "Cookie": "${OPERA_COOKIE}",
  "Authorization": "${KONTRAMARKA_AUTH}"
}
```

Values come from `TARGET_SECRETS`, one flat JSON object holding all of them, so adding a site doesn't need a workflow change:

```json
{
  "OPERA_COOKIE": "session=abc123; cf_clearance=xyz",
  "KONTRAMARKA_AUTH": "Bearer eyJhbGciOi..."
}
```

A name missing from `TARGET_SECRETS` is looked up in the environment; a name found in neither fails the config load, so a typo never sends a literal `${NAME}` header.

**Log masking.** GitHub Actions masks a secret only as the whole string, so a single value from inside `TARGET_SECRETS` could show up unmasked in logs. At startup the tool prints `::add-mask::<value>` for every value, which makes GitHub mask each one individually. Outside GitHub Actions these lines would print the values in plain text, so for local runs set `MASK_SECRETS=false`.

## Formats

`format` is required on every target and chooses both the parser and the path syntax, regardless of the server's `Content-Type` header:

| `format` | Parser | Path syntax |
|---|---|---|
| `html` | goquery | CSS selectors (append `@attr` for attributes; bare `@attr` reads the matched element) |
| `json` | gjson | [gjson paths](https://github.com/tidwall/gjson/blob/master/SYNTAX.md); invalid JSON bodies fail |
| `xml` | xmlquery | [XPath](https://developer.mozilla.org/en-US/docs/Web/XML/XPath) expressions (RSS, Atom, etc.) |

## Fields

Every target defines one ordered `fields` array. Each entry extracts one named value relative to each `item_path` match:

- `name` — unique non-empty identifier used as the key inside `state/<name>.json`
- `path` — explicit relative selector, XPath or gjson path. Use `"."` to read the matched item's own value in all three formats (never omitted)
- `mode` — optional:
  - `both` (default): compared for changes and included in message records
  - `display_only`: included in message records (e.g. clickable `link`), never triggers change alerts
  - `track_only`: compared for changes (`old → new`), omitted from message records
- `threshold` — optional numeric filter on tracked fields (see [Thresholds](#tracking-changes-item_key-and-thresholds))

Every target must have at least one tracked field and at least one displayed field. Field order controls both edit order and the ` | `-joined record shown in messages.

- A field matching several elements contributes all of them, space-separated.
- Empty fields are skipped in display records; an item where every field is empty is skipped.
- Whitespace is normalized (trimmed, runs of spaces and newlines collapsed to one space), so reindented markup doesn't show up as changes.
- Relative `href` values in HTML fields become absolute links (`/uk/car_1.html` → `https://auto.ria.com/uk/car_1.html`), so they are clickable in Telegram.

### HTML examples

**Single value with `"path": "."`:**

```json
{
  "name": "opera-march",
  "endpoint": "https://opera.com.ua/afisha?month=01-03-2026",
  "format": "html",
  "item_path": ".right_part .title a",
  "fields": [
    { "name": "title", "path": "." }
  ]
}
```

**Container attribute with `"@class"`:**

```json
{
  "name": "figaro-dates",
  "endpoint": "https://kontramarka.ua/uk/vesilla-figaro-72721.html",
  "format": "html",
  "item_path": "div[class*=showDate-]",
  "fields": [
    { "name": "date_class", "path": "@class" }
  ]
}
```

**Filtering in CSS selectors:**

Keep filtering native inside `item_path` using CSS pseudo-classes such as `:matches((?i)концерт)`, `:containsOwn("Київ")`, `:has(...)` and `:not(...)`. For example, `opera-december-concerts` matches only concerts with tickets on sale:

```json
{
  "name": "opera-december-concerts",
  "endpoint": "https://opera.com.ua/afisha?month=01-12-2026",
  "format": "html",
  "item_path": ".item:has(.bay a):has(.title a:matches((?i)концерт))",
  "fields": [
    { "name": "date", "path": ".date" },
    { "name": "time", "path": ".row_date b:first-of-type" },
    { "name": "title", "path": ".title a" },
    { "name": "link", "path": ".bay a@href" }
  ],
  "pagination": { "start": 0, "max_pages": 6, "page_items_path": ".right_part .title a" }
}
```

### JSON examples

Point `item_path` at the array (`events`) and list gjson paths relative to each element. Nested objects and arrays work directly:

| `path` | Reads |
|---|---|
| `.` | the matched scalar element itself (e.g. `item_path: "tags"`) |
| `price.usd` | a field of a nested object |
| `photos.0.url` | a field of the first array element |
| `tags.#.name` | a field of every array element, space-separated |

```json
{
  "name": "events-with-changes",
  "endpoint": "https://api.example.com/events",
  "format": "json",
  "item_path": "events",
  "item_key": ["id"],
  "fields": [
    { "name": "title", "path": "title" },
    { "name": "price", "path": "price.uah", "threshold": { "percent": 1 } }
  ],
  "image_path": "photos.0.url"
}
```

### XML examples (RSS, Atom)

```json
{
  "name": "opera-rss",
  "endpoint": "https://opera.example/feed.xml",
  "format": "xml",
  "item_path": "//item",
  "item_key": ["guid"],
  "fields": [
    { "name": "published", "path": "pubDate" },
    { "name": "title", "path": "title" },
    { "name": "link", "path": "link", "mode": "display_only" }
  ],
  "image_path": "enclosure/@url"
}
```

For single-value XPaths such as `"item_path": "//entry/link/@href"`, use `"fields": [{ "name": "link", "path": "." }]`.

## Pagination

Set `pagination` to scan a paginated listing page by page. Starting at `pagination.start` (default `0`), the tool fetches `start`, `start+1`, ..., up to `pagination.max_pages` pages total, overwriting or adding `pagination.param` (default `page`) on `endpoint`.

Pagination stops when any of these happens:

- the page has no `page_items_path` items (past the last page)
- the page has the exact same `page_items_path` items as the previous page (site repeats the last page for out-of-range numbers)
- the request fails (on the first request this fails the target; later requests give a [partial scan](#safety-guards))
- `pagination.max_pages` pages have been fetched (the watched window is complete)

A page with zero `item_path` matches does **not** stop pagination when `page_items_path` is set to an unfiltered selector (for example `"page_items_path": "a.product-card@data-car-id"` on a Kyiv-filtered search).

## Tracking changes: `item_key` and thresholds

### Identity and `item_key`

- **Without `item_key`**, an item is identified by all of its tracked field values in order (`display_only` fields are excluded). Changing a tracked field looks like one item removed and another added.
- **With `item_key`**, edits to tracked fields are reported as `old → new`:

```
[mini-kyiv] Changed:
20 100 $ → 20 050 $
70 тис. км → 71 тис. км

MINI Hatch 2018 | 20 050 $ | 71 тис. км | https://auto.ria.com/uk/auto_mini_hatch_38613607.html
```

`item_key` is a list of paths relative to each `item_path` match:

| Format | Single ID | Nested and composed |
|---|---|---|
| HTML | `["@data-car-id"]` | `[".seller .id", ".car@data-id"]` |
| XML | `["guid"]` | `["guid", "seller/@id"]` |
| JSON | `["id"]` | `["seller.id", "car.vin"]` |

- Every item must have every key part, and two items on the same page with different tracked values must not share a key; otherwise the target fails and its state is kept.
- Single keys stay verbatim (`"38613607"`); composite keys escape `\` and `|` and preserve empty positions so distinct records never collide.
- Adding or dropping configured fields is silent: new fields are saved on the next run and compared from then on.

### Thresholds

Any tracked field on a target with an explicit `item_key` (not using the threshold field as part of `item_key`) can set one inclusive limit:

- `"threshold": { "absolute": 30 }` — ignore numeric changes `<= 30` (both up and down)
- `"threshold": { "percent": 0.5 }` — ignore numeric changes `<= 0.5%` (`100 × |new - saved| <= percent × |saved|`; zero to nonzero always alerts)

How thresholds and state interact:

- **Compared against the last accepted value**, not the previous poll. With `absolute: 30`, `$20,000 → $19,970` sends nothing and **does not rewrite state**. A later poll at `$19,969` alerts `$20,000 → $19,969` and then saves `$19,969` after delivery succeeds.
- **Per-field acceptance.** If mileage changes `70 → 71` while price drops `$20,000 → $19,980` (suppressed), only mileage is reported (the caption shows the current `$19,980`), `71` is saved and `$20,000` stays as the saved price baseline.
- **Display-only fields** never cause a state write on their own; they refresh in state when that item has an accepted change so later removal messages stay accurate.
- **Number parsing** uses exact decimal arithmetic (`math/big.Rat`): a value must contain one number token, with surrounding text treated as the unit. Spaces and commas (in 3-digit groups) are thousands separators only, and `.` is the decimal separator only. Missing/ambiguous numbers (such as European decimal commas like `19,99 €`) or unit changes (`$` → `€`) fall back to normal text comparison.

### State format

Every target uses one unified JSON format in `state/<name>.json` — an object mapping item keys to accepted field snapshots (empty state is `{}`):

```json
{
  "38613607": {
    "link": "https://auto.ria.com/uk/auto_mini_cooper_38613607.html",
    "mileage": "70 тис. км",
    "name": "MINI Cooper 2018",
    "price": "15 350 $"
  }
}
```

Legacy list-format state files (`[...]`) are rejected with an error asking to convert or delete the file.

## Photos in messages

Set `image_path` to receive each added or changed item as a photo with the display record as its caption. Items without an image and removed items are sent in the text message.

| Format | `image_path` | Example |
|---|---|---|
| HTML | CSS selector inside each `item_path` match, ending with `@attr` | `.product-card-gallery img@data-src` |
| XML | XPath relative to each match | `enclosure/@url` |
| JSON | gjson path relative to each match | `photos.0.url` |

The first `http(s)` image of each item is used, and relative image URLs are made absolute. **The image URL is never compared or saved in `state/`**, because sites often rotate CDN hosts.

**Example — MINI cars in Kyiv on auto.ria.com:**

```json
{
  "name": "mini-kyiv",
  "endpoint": "https://auto.ria.com/uk/search/?search_type=1&...",
  "format": "html",
  "item_path": "a.product-card:has(.grid-wrapper > div:nth-child(4) span:containsOwn(\"Київ\"))",
  "item_key": ["@data-car-id"],
  "fields": [
    { "name": "name", "path": ".titleS" },
    { "name": "price", "path": ".titleM", "threshold": { "absolute": 30 } },
    { "name": "mileage", "path": ".grid-wrapper > div:nth-child(1)" },
    { "name": "link", "path": "@href", "mode": "display_only" }
  ],
  "image_path": ".product-card-gallery img@data-src",
  "pagination": { "start": 0, "max_pages": 2, "page_items_path": "a.product-card@data-car-id" }
}
```

A new car arrives as its photo with this caption:

```
[mini-kyiv] Added:
MINI Hatch 2019 | 17 000 $ | 40 тис. км | https://auto.ria.com/uk/auto_mini_hatch_32983796.html
```

Kyiv is kept only in the `item_path` filter so cars outside Kyiv are ignored without repeating the constant city in every message or state file. The `$30` price threshold filters out small per-poll exchange-rate jitter on cars priced in another currency while still alerting once cumulative movement exceeds `$30`.

## Safety guards

The saved state is the only memory of what was already reported, so the tool refuses to overwrite it with results that look broken:

- **Fetch failure** — the state is kept, the error is sent to Telegram, and the next scheduled run simply tries again. There are no in-run retries; the schedule is the retry.
- **Telegram failure** — the state is saved only after every message was delivered, including the baseline of the first run. If sending fails, the next run sends all changes again.
- **Suspicious result** — an empty result after a nonempty baseline, removals above `guard.max_removed_ratio`, or a previously populated field going empty across all items triggers confirmation. The warning lists all applicable removal counts and emptied fields, including `display_only`. A held scan writes `keys`, structured `issue` and `runs` to `state/<name>.pending.json` before attempting one warning per streak. Acceptance requires `guard.confirm_runs` matching full scans (default 2). Different keys or violations restart confirmation. Legacy `reason`/`values` files do not count toward a new streak.
- **Partial scan** — when a page after the first fails, the tool reports only **added** and qualifying **changed** items and preserves unseen items and suppressed baselines. It saves no baseline on a partial first run and refuses updates when a previously populated field is empty across all fetched items. Partial scans never advance confirmation. A recovered field or a key absent from the pending result cancels that streak, even if another field is still broken. Inconclusive partial scans and failed fetches leave it intact.
- **Response size** — bodies above 10 MB fail the target instead of being truncated.

## Requests and blocking

Requests carry a Chrome-like header set (`User-Agent`, `Accept`, `Accept-Language`, `Sec-Fetch-*`, `sec-ch-ua*`) and a cookie jar, so cookies set by the first page are sent with the following ones. Any header in a target's `headers` overrides the default.

Cloudflare Bot Management checks the TLS fingerprint and runs a JavaScript challenge, which headers can't pass. Such responses (`cf-mitigated: challenge`) fail with a clear "cloudflare challenge" error. GitHub Actions runners use datacenter IPs that Cloudflare often flags; running from a home IP may work where Actions doesn't.

## Telegram messages

Messages are prefixed with the target name, e.g. `[opera-december-concerts] State changed: ...`. Long change lists are split into several messages marked `(1/3)`, `(2/3)`, ... instead of being truncated. Link previews are disabled.

The first run of a target sends `First run, baseline of N values` followed by all items. Delete `state/<name>.json` to get this list again.

With `image_path`, each added or changed item is a separate photo message, and Telegram downloads the image from its URL. If Telegram refuses the image (HTTP 400) or the caption is too long, the same text is sent with the image URL instead.

Messages are sent one second apart. When Telegram answers with a rate limit (HTTP 429), the tool waits as long as Telegram asks, up to 2 minutes, and retries up to 4 times.

## Running locally

### Build and run once

```bash
export TELEGRAM_BOT_TOKEN="123456:ABC..."
export TELEGRAM_CHAT_ID="-100123456789"
export TARGET_SECRETS='{"OPERA_COOKIE": "session=abc"}'  # only if targets.json uses ${...}
export MASK_SECRETS=false                                # local runs: don't print secret values

go build -o poller .
./poller
```

### Code layout

`main.go` in the root only wires signals and calls `tracker.Run`. All logic lives in `internal/tracker`:

| File | Responsibility |
|---|---|
| `run.go` | Run all targets, report failures |
| `target.go`, `fields.go` | Strict config schema, validation, resolved target and field subsets |
| `config.go` | Load `targets.json`, resolve and mask secrets |
| `fetch.go` | HTTP requests, browser headers, explicit format parsing |
| `paginate.go` | Single-page and explicit-window paginated scans |
| `extract.go`, `extract_formats.go` | Named field extraction, composite keys, HTML/JSON/XML readers |
| `threshold.go` | Exact decimal parsing (`math/big.Rat`) and absolute/percent thresholds |
| `changes.go` | Structured field changes and next accepted state |
| `messages.go` | Notification text, photo captions and guard warnings |
| `guard.go` | Pure scan inspection and confirmation decisions |
| `tracker.go` | Per-target delivery and state transitions |
| `state.go`, `pending.go` | Atomic file storage for accepted snapshots and pending scans |
| `notify.go` | Message splitting, Telegram |

### Run tests

```bash
go test -race ./...
```

Unit tests cover config parsing and validation (including committed `targets.json` and `state/*.json`), explicit format parsing, HTML/JSON/XML extraction and `.` paths, field modes, composite keys, numeric thresholds and cumulative state preservation, safety guards, Telegram messages, and pagination against a local `httptest` server — no network needed.

`cmd/approve` and `cmd/notifications` are separate helper scripts, run with `go run ./cmd/approve` / `go run ./cmd/notifications`.

### Linting

Static analysis uses [golangci-lint](https://golangci-lint.run/) v2 (config in `.golangci.yml`): correctness (`govet`
incl. `fieldalignment` struct padding and `shadow`, `staticcheck`, `errcheck`), efficiency (`prealloc`, `perfsprint`, `gocritic`), style/modern Go (`revive`, `modernize`, `intrange`), security (`gosec`, `noctx`) and formatters (`gofumpt`, `goimports`).

```bash
golangci-lint run      # lint
golangci-lint fmt      # auto-format
```

After lint and tests pass on `main` pushes or manual **Actions → CI → Run workflow**
runs, `android-armv7` builds the Android 9 executable with the runner's NDK.
Download `poller-android-armv7-<commit SHA>` from the run's **Artifacts** section
within 14 days. Extract it on the Mac and run `shasum -a 256 -c poller.sha256`
in the extracted directory. ZIP extraction can drop execute permissions; use
`chmod 700 poller` on the phone before testing. CI does not deploy the artifact.
On `main`, `publish-android` also commits the executable and checksum to
`bin/android-armv7/` if changed. This requires Actions write access to `main`.
Wait for the bot commit and pull it with Git. No GitHub CLI or phone token is needed.

### Schedule with cron (Linux/macOS)

```bash
crontab -e
```

Add a line (runs every 3 hours):

```
0 */3 * * * cd /path/to/state-tracker && ./poller
```

Make sure the environment variables are available to cron. You can source an env file:

```
0 */3 * * * cd /path/to/state-tracker && set -a && . ./.env && set +a && ./poller
```

### Schedule with launchd (macOS)

Create `~/Library/LaunchAgents/com.state-tracker.plist` and load it with `launchctl load`.

## Running on a Termux phone

The phone runs the repository binary by default, or builds it locally with
`--native`. Use the Mac only to deploy and
manage it. No root, cloud account or port forwarding needed. Use trusted Wi-Fi,
reserve a LAN address and never expose SSH on the internet.

### 1. Phone: install Termux and Termux:Boot

Tested on a Samsung Galaxy J7 (2017), SM-J730FM, Android 9. The current
[deployment script](scripts/deploy.sh) checks for `armeabi-v7a` support
(32-bit ARM). A 64-bit CPU does not necessarily mean 64-bit Android.

1. Connect the phone and Mac to the same trusted home Wi-Fi. Avoid guest
   networks that prevent devices from reaching each other. Keep the phone
   powered and allow space for packages, Go's build cache and releases.
2. On the phone, open [Termux on F-Droid](https://f-droid.org/packages/com.termux/).
   Scroll to **Versions** and tap **Download APK** for a compatible release.
   The universal APK works on 32-bit ARM. You don't need the F-Droid client.
3. Open the APK. If Android blocks it, allow **Install unknown apps** for the
   browser or file manager used to open it. Install Termux, launch it and
   wait for the initial environment to finish installing.
4. Install [Termux:Boot from F-Droid](https://f-droid.org/packages/com.termux.boot/)
   the same way. **Open Termux:Boot once** so Android allows it to receive
   boot events. Turn off the install permission granted in step 3.

Use the same source for both apps. Play Store, GitHub and F-Droid signatures
can differ. If Android reports “App not installed”, check for an existing
installation from another source. **Uninstalling Termux deletes its private
files**, including tracker state, so back up before changing sources.

### 2. Phone: install packages and identify the device

Run in the **Termux terminal**, not on the Mac:

```bash
pkg update && pkg upgrade -y
pkg install -y openssh termux-services python tar coreutils
# Optional: compile on the phone with ./scripts/deploy.sh --native
pkg install -y golang
```

Open a new Termux session after installation so the service environment loads.
OpenSSH provides `sshd`, `termux-services` supervises SSH and the poller,
Python runs the scheduler and controls, `coreutils` provides `sha256sum`,
and `tar` unpacks releases. No `pip install`,
Git checkout on the phone or shared-storage permission is required.

```bash
getprop ro.build.version.release
uname -m
getprop ro.product.cpu.abi
whoami
if command -v go >/dev/null; then go version; go env GOOS GOARCH; fi
python --version
command -v sshd sv sha256sum tar termux-wake-lock
df -h "$HOME"
```

On the J7, Android reported `9`, ABI `armeabi-v7a`, username `u0_a362`,
Go `go1.27.5 android/arm` and Python `3.14.11`. Use **your** `whoami` output,
not the example username. For native builds, check the two lines from `go env`: they must
be `android` and `arm`. Use Go at least as new as [go.mod](go.mod) on both devices.

### 3. Phone: find the SSH address and start SSH

On Samsung open **Settings → Connections → Wi-Fi**, tap the connected network
or its gear icon, then look under **Advanced** or **View more** for **IP address**.
Use the phone's Wi-Fi **IPv4** address, for example `192.168.1.100`. If the
phone doesn't show it, check the router's connected devices or DHCP leases.
Reserve that address for the phone in the router so it survives reconnects.

- `HostName` is this LAN address, **not** the router/gateway, public IP,
  Bluetooth device name, or the output of `hostname` (often `localhost`).
- `Host tracker-phone` is a nickname you choose on the Mac. It needs no DNS entry.
- `User` is the Termux `whoami` result. `Port` is `8022`, Termux's SSH default.

In Termux, set a strong password for the initial connection, start the SSH
server and request a wake lock. `passwd` does not echo typed characters.

```bash
passwd
sshd
termux-wake-lock
ssh-keygen -lf "$PREFIX/etc/ssh/ssh_host_ed25519_key.pub"
```

Keep the displayed `SHA256:` host fingerprint for the next step. This identifies
the **phone**, not the Mac's deployment key. The Termux notification should now
offer **Release wakelock**. Leave it held.

### 4. Phone: allow screen-off operation on Samsung

Menu names vary by firmware. On Android 9 check:

- **Settings → Apps → Termux → Battery**: enable **Allow background activity**.
  Under **Optimize battery usage**, select **All apps** and turn optimization
  **off** for Termux. Repeat for Termux:Boot where available.
- **Settings → Device care → Battery → ⋮ → Settings → Sleeping apps**:
  remove both apps if listed. On a dedicated phone, disable **Put unused apps
  to sleep**, **Auto-disable unused apps** and **Adaptive battery** if present.
- **Device care → Battery → Power mode**: select **Optimized**, not power saving.
  Turn off adaptive power saving if present. Do not force-stop Termux.

See [Samsung background settings with screenshots](https://dontkillmyapp.com/samsung).
These settings reduce interruptions, but the screen-off and reboot tests below
are what verify the setup.

### 5. Mac: verify SSH and configure key-based access

Run all Mac commands from the **repository root**. Check `go version` (native builds only),
`python3 --version` (3.11+), and `command -v git ssh ssh-keygen ssh-copy-id tar shasum`.
With Homebrew, install missing Go or Python using `brew install go python`.

Replace both example values below. Keep this terminal open for the key-copy step.

```bash
PHONE_IP=192.168.1.100
PHONE_USER=u0_a362
ssh -p 8022 "$PHONE_USER@$PHONE_IP"
```

Compare the displayed ED25519 fingerprint with the one shown on the phone
before typing `yes`. If SSH selects a different key type, compare against the
corresponding `ssh_host_*_key.pub` on the phone. Enter the Termux password,
run `whoami` to confirm the account, then `exit` to return to the Mac.

On the Mac, create a dedicated key **only if you don't already have one**:

```bash
umask 077
mkdir -p .local
chmod 700 .local
if [ ! -e .local/id_ed25519 ] && [ ! -e .local/id_ed25519.pub ]; then
  ssh-keygen -t ed25519 -f .local/id_ed25519 -C state-tracker
fi
chmod 600 .local/id_ed25519
ssh-copy-id -i .local/id_ed25519.pub -p 8022 "$PHONE_USER@$PHONE_IP"
```

Enter the Termux password when prompted. Only the `.pub` file goes to the
phone. If you set a key passphrase, run `ssh-add .local/id_ed25519` before
using the noninteractive scripts. Git ignores `.local/`; exclude it from
shared archives too. Never upload the private key or secrets.

Create `.local/phone.ssh` with **your** IP and user. The scripts pass this
file explicitly to SSH; no change to `~/.ssh/config` is needed.

```sshconfig
Host tracker-phone
    HostName 192.168.1.100
    User u0_a362
    Port 8022
    IdentityFile .local/id_ed25519
    IdentitiesOnly yes
```

```bash
chmod 600 .local/phone.ssh
ssh -F .local/phone.ssh -o BatchMode=yes -o StrictHostKeyChecking=yes tracker-phone \
  'whoami; python --version; command -v sv sha256sum tar termux-wake-lock'
```

This must succeed without a password prompt. Repeat with the screen off.
If it times out, check Wi-Fi isolation, IP changes and battery settings.
If refused, run `sshd` in Termux and check port `8022`. If password login
works but batch mode fails, check the username, public key installation and
SSH agent. If the IP changes, update `HostName` and verify the fingerprint
again. Never bypass a host-key warning.

For an idle phone the scripts allow a 45-second SSH connection timeout and
up to three connection attempts. OpenSSH retries connection setup only, not
remote commands. Keepalives apply only after a connection is established.

If `status` reports **No route to host** or **connect to host … Operation timed out**,
the Mac couldn't reach the phone before SSH authentication. `UNKNOWN` does
not mean the poller stopped. Successful outbound polls don't prove the phone
is reachable from the LAN. Retry `./scripts/poller.sh status`
from the same terminal. Check the phone's current Wi-Fi IP against `HostName`
in `.local/phone.ssh`, then run `route -n get PHONE_IP` and `arp -n PHONE_IP`
on the Mac (replace `PHONE_IP` with the address). Check for VPN routing or
guest Wi-Fi isolation. If one terminal app works and another fails, check
**System Settings → Privacy & Security → Local Network** for the failing app
(Terminal, iTerm or the IDE). On the phone, check the service independently
with `sv status "$PREFIX/var/service/state-tracker"`.

### Deploy and verify before cutover

From the repository root on Mac, choose **one** deployment method:

- **Repository binary (default):** `git pull --ff-only` on `main` after
  `publish-android` succeeds, then `./scripts/deploy.sh` or `./scripts/deploy.sh --binary`.
  Both devices verify SHA-256. This deploys the checked-out binary, not unbuilt Go edits.
- **Native alternative:** `./scripts/deploy.sh --native` runs local tests,
  transfers Go source and configuration and compiles on the phone. The first
  build downloads Go dependencies and can take several minutes. Use this when
  testing local changes or before the first binary commit.

Both paths run a disabled-target smoke test before switching releases.
For a first deployment, verify the phone before importing real state:

```bash
./scripts/poller.sh fixture
./scripts/poller.sh status
./scripts/poller.sh history
```

Deployment installs the runit service at `$PREFIX/var/service/state-tracker`
and the boot script at `~/.termux/boot/60-state-tracker`. The boot script
acquires a wake lock and starts enabled services. The installer enables the
packaged `sshd` service for the next boot without interrupting the current
SSH session. After reboot, `sv status "$PREFIX/var/service/sshd"` in Termux
should show `run:`. If SSH is unavailable, open Termux and run
`sv up "$PREFIX/var/service/sshd"` locally to recover.

First install is paused. While `fixture.json` exists, the supervisor overrides
`POLL_INTERVAL_MINUTES` with **1 minute** to test scheduling and reboot recovery.
Each `FIXTURE` run uses a disabled dummy target, fake credentials and no heartbeat.
Stopping the fixture restores the configured production interval (default 30 minutes).
Leave any existing scheduler in place during testing. Turn off the screen
for 30 minutes and check history for gaps. Reboot,
unlock once, and verify SSH and new `FIXTURE` entries without launching Termux.
Then `./scripts/poller.sh stop` to clear fixture mode. Reboot again and check
that status stays paused. Don't switch if the phone misses scheduled runs.

### Secrets and Healthchecks

Keep `.local/secrets.json` in the Git-ignored directory on Mac, owned by you,
mode `0600`. Fill it locally; never paste credentials in shell commands or chat.
On the Mac, run `touch .local/secrets.json && chmod 600 .local/secrets.json`,
then open it in your editor. For a new installation use this template:

```json
{
  "TELEGRAM_BOT_TOKEN": "replace locally",
  "TELEGRAM_CHAT_ID": "replace locally",
  "TARGET_SECRETS": {},
  "HEALTHCHECKS_URL": ""
}
```

`./scripts/poller.sh secrets sync` validates and replaces the entire phone file
over SSH. Changes take effect next scan. The supervisor sets `MASK_SECRETS=false`.
To add a header secret, insert its key/value in `TARGET_SECRETS`, sync, then
deploy the `${NAME}` reference. To rotate, edit, sync and revoke the old value.
To remove, deploy without the reference before deleting the key and syncing.
Remove or blank `HEALTHCHECKS_URL` to turn off pings; pause the external check too.

For optional monitoring, create a check at [Healthchecks.io](https://healthchecks.io/)
and put its private ping URL in `HEALTHCHECKS_URL` before syncing. Use a fresh
URL if a previous URL was exposed. In the Healthchecks.io dashboard, open the
check and set **Period: 30 minutes** and **Grace Time: 10 minutes**. Enable a
notification channel. The poller sends one ping per completed scan, not a
separate timed heartbeat. If you change the polling interval, update the
dashboard period to match. With the defaults, expect a down alert after about
40 minutes without a ping. Pause the check during maintenance. A ping measures
completion, not target success: target failures still go to Telegram. No ping on
startup errors or interrupted scans. Delivery timeout is 5 seconds, no redirects;
delivery failures don't change the poll exit code.

### Cutover and recovery

Check that `targets.json` matches the live workflow (including `TARGETS_FILE`
overrides). Sync secrets, then confirm **Poll endpoint** on `main` has only
`workflow_dispatch`. Leave the workflow enabled for manual use. Wait for queued
and running polls to finish before taking the snapshot:

```bash
umask 077
cfg="$PWD/.local"
git fetch origin main
git archive --format=tar -o "$cfg/baseline.tar" FETCH_HEAD state/
./scripts/poller.sh import "$cfg/baseline.tar"
./scripts/poller.sh run
./scripts/poller.sh history
./scripts/poller.sh logs
./scripts/poller.sh status
```

Import accepts only a paused, empty, never-imported installation. It includes
pending guards. `run` performs a real poll even while paused; without snapshots
the poller may send every item. Verify results and heartbeat receipt if enabled,
then `./scripts/poller.sh start`. Start schedules an immediate scan. Check
history overnight and confirm GitHub polling remains manual-only.

To back up, `./scripts/poller.sh backup` prints the private local tar path.
Retry if a poll owns the lock. Keep backups off-phone. To roll back to GitHub,
stop the phone, back up again, extract that trusted archive in an empty directory
and replace tracked `state/` including deletions. Review and push to `main` while
the workflow is manual-only. Reconcile secrets and targets before running it.

### Operations and tuning

Run `./scripts/poller.sh help` for phone controls and `./scripts/deploy.sh help`
for build options. Both work offline without SSH configuration. `-h` and
`--help` are aliases. For the proposed replacement of the Python supervisor,
see the [Termux Go migration plan](docs/termux-go-migration.md).

Run `./scripts/poller.sh run` for one immediate poll without changing the schedule.
It respects fixture mode and refuses
overlapping runs. Outside fixture mode it can send notifications even while paused.

Use `./scripts/poller.sh` with `start`, `stop`, `run`, `status`, `history`
(last ten runs), or `logs` (last 100 lines of current log). Status distinguishes
SSH failure from paused, waiting, active, failed and overdue. Times are UTC.
Stopping disables automatic startup across reboots and releases. The boot hook
still acquires a wake lock and starts SSH. Android may require first unlock.

`status` also shows the SSH listener PID and uptime from runit. This measures
the current server process, not the login session or continuous Wi-Fi availability.

To compare supervisor costs, take two samples while `status` shows `WAITING`:

```sh
./scripts/poller.sh resources start  # Replace ~/.state-tracker/resources.json on phone
./scripts/poller.sh resources        # Preview anytime without saving
./scripts/poller.sh resources capture # Save an intermediate report; repeat as needed
./scripts/poller.sh resources stop    # Save final report and clear baseline, not polling
./scripts/poller.sh resources history # Show saved reports even after stop or reboot
```

No background monitoring or redeploy needed. The report uses actual elapsed
time, separates supervisor CPU from completed children (including Go scans),
and shows start/end supervisor RSS, not peak memory or battery usage.
Each report compares against the same `start`, not the previous capture.
UTC-stamped reports accumulate in `~/.state-tracker/resources-history.txt`
on the phone, separate from poll execution history. Restart the measurement
after reboot or supervisor restart. For a 24-hour comparison, run `resources stop`
before changing versions, then `resources start` on the new version.

### Update phone targets or settings

After initial deployment, edit the local file and run the matching command:

```sh
./scripts/poller.sh targets sync  # targets.json
./scripts/poller.sh config sync   # deploy/termux/config.env
```

Each replaces one whole file, not a merge. No commit, binary transfer or
manual restart needed. Sync while idle; retry if busy. The phone reuses its
installed executable and scripts, keeps snapshots and secrets, and preserves
paused state. New targets apply on the next scan. Sync new secrets first.
Sync checks target structure and installed secret references; the Go poller
checks the full schema at scan time. A full `./scripts/deploy.sh` still
ships both files from your checkout.

Edit [deploy/termux/config.env](deploy/termux/config.env) to change
`POLL_INTERVAL_MINUTES` (30), `LOG_MAX_BYTES`
(1048576 per file), or `LOG_BACKUPS` (5 rotated files). Update the external
check separately. Missed intervals are skipped, concurrent polls blocked, and
scans terminated after five minutes plus shutdown grace. Logs live under
`~/.state-tracker/` on phone alongside private state and secrets, outside
versioned releases. Deploy while idle; the `current` symlink switches atomically
and `previous` points to the preceding release. To roll back code, redeploy a
known-good checkout. Treat logs as private.

### Execution history and website snapshots

All paths below are **on the phone**, under `~/.state-tracker/`
(`/data/data/com.termux/files/home/.state-tracker/` in Termux), outside releases:

- `history` — JSON array of the last ten completed runs, including fixture runs,
  start times, durations, outcomes and exit codes. Read with `./scripts/poller.sh history`.
- `active`, `next`, `heartbeat` — current start time (only during a scan), next
  scheduled start and last successful heartbeat, respectively.
- `poll.log` and `poll.log.1`, etc. — current and rotated execution logs.
- `state/<target>.json` — accepted website snapshots used to detect changes.
  `state/<target>.pending.json` holds suspicious results awaiting confirmation.

After deploying the updated controls with `./scripts/deploy.sh`, run
`./scripts/poller.sh clear-history --yes` from the Mac to permanently erase
**only execution history**. It refuses to run during a poll. Status shows
`NO HISTORY` while waiting for the next scan. Logs, heartbeat, schedule,
website snapshots and pending guards are preserved. `backup` saves website
snapshots, not execution history. Deleting snapshots can resend every item.

To reset **all website snapshots** on the phone, including disabled targets
and pending guards, run from the Mac:

```bash
./scripts/poller.sh stop
./scripts/poller.sh clear-snapshots --yes
```

This saves a private archive under `.local/state.*` on the Mac and prints its
path. The phone verifies that the archive matches current snapshots before
clearing them. History, logs, secrets and GitHub state are unaffected.
Polling stays paused. To undo, use `./scripts/poller.sh import ARCHIVE_PATH`
with the printed path **before** running or starting the poller.

**Starting without restoring sends all matching items as a new baseline.**
Run `./scripts/poller.sh start` when ready. Clear history separately if needed.

## Running on GitHub Actions

`.github/workflows/poll.yml` is a manual fallback. Neither pushes nor a schedule
start it. **Actions → Poll endpoint → Run workflow** performs a real scan and
commits `state/` back to the selected branch. The phone uses separate state:
running both can resend notifications. For an immediate scan on the phone,
use `./scripts/poller.sh run` instead.

Poll doesn't run tests or wait for CI. It validates `targets.json` before fetching anything, and reports a mistake to Telegram as `Bad config: ...`.

### Setup

1. Fork this repository
2. Edit `targets.json` with your targets
3. Go to **Settings > Secrets and variables > Actions**
4. **Secrets** tab: add `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`, and `TARGET_SECRETS` if `targets.json` uses `${...}` placeholders
5. **Variables** tab (optional): `TARGETS_FILE`
6. Trigger a run manually when ready.

State is committed even when some target failed, so the other targets keep their progress.

### Optional: restore scheduled polling

Only after stopping the phone and reconciling state, add `schedule` alongside
`workflow_dispatch` in `.github/workflows/poll.yml`:

```yaml
on:
  workflow_dispatch:
  schedule:
    - cron: '17 */4 * * *'  # every 4 hours, at minute 17
```

Prefer an off-minute (like `17`) over `0`: top-of-hour schedules are GitHub's busiest slot and get delayed or dropped.

### Run manually

Click **Actions > Poll endpoint > Run workflow** to trigger a run at any time, regardless of the schedule.

### Disable the schedule

Either:

- **Disable the workflow**: Actions > Poll endpoint > three-dot menu > Disable workflow
- **Remove the schedule trigger**: delete the `schedule` block from `poll.yml`, keeping `push` (configuration changes) and `workflow_dispatch` (manual runs)

## Migrating from older configs

If upgrading from the previous `track_path` / `track_fields` schema:

1. Set explicit `"format": "html" | "json" | "xml"` on every target (`auto` is removed)
2. Rename `track_path` → `item_path`
3. Replace `track_fields` with an ordered `fields` array of `{ "name", "path", "mode?", "threshold?" }` objects (use `"path": "."` for single-value targets)
4. In `pagination`, rename `max` → `max_pages`, `item_path` → `page_items_path`, and set `start` if pages start at `1`
5. Convert any list-format `state/<name>.json` (`[...]`) to keyed snapshots (`{key: {fieldName: value}}`) or delete it to start from a new baseline
