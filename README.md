# State Tracker

A lightweight tool that polls JSON APIs, HTML pages or XML feeds, extracts values at a configurable path, and sends a Telegram notification when the set of values changes (new items appear, existing ones disappear or change). One run can track several completely different sites.

Works anywhere: run it locally with cron, launchd, Task Scheduler, or any other scheduler — or fork this repo and let GitHub Actions handle it for free.

## How it works

For every target in `targets.json`:

1. Fetches the `endpoint` (JSON, HTML or XML), page by page if `pagination` is set
2. Extracts values using `track_path` — a [gjson](https://github.com/tidwall/gjson) path for JSON, a CSS selector for HTML, an XPath for XML
3. Compares the extracted set against the previously saved state in `state/<name>.json`
4. Sends a Telegram message listing added, removed and, with [`item_key`](#tracking-changes-item_key), changed values (if any), with photos if `image_path` is set. The first run has nothing to compare with, so it sends every item as the baseline
5. Saves the new set, but only after the message went out (see [Safety guards](#safety-guards))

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
    "track_path": ".item:has(.bay a):has(.title a:matches((?i)концерт))",
    "track_fields": [".date", ".row_date b:first-of-type", ".title a", ".bay a@href"],
    "headers": { "Cookie": "${OPERA_COOKIE}" },
    "pagination": { "max": 20, "param": "page", "item_path": ".right_part .title a" },
    "guard": { "confirm_runs": 2, "max_removed_ratio": 0.8 }
  }
]
```

| Field | Required | Description |
|---|---|---|
| `name` | yes | Unique, `[a-z0-9-]+`. Used in messages and as the state file name `state/<name>.json` |
| `endpoint` | yes | Absolute `http(s)` URL to poll |
| `track_path` | yes | gjson path (JSON), CSS selector (HTML) or XPath (XML) extracting the values to track. For HTML append `@attr` to extract an attribute instead of text |
| `format` | no | `html`, `json`, `xml` or `auto` (default). `auto` detects from the `Content-Type` header (see [Formats](#formats)) |
| `track_fields` | no | Selectors, XPaths or gjson paths evaluated inside each `track_path` match, joined into one record (see [Composite records](#composite-records)) |
| `item_key` | no | List of paths that identify an item, so an edit is reported as `old → new` instead of removed + added. Requires `track_fields` (see [Tracking changes](#tracking-changes-item_key)) |
| `image_path` | no | Where to find the image of each item, to send new items as photos (see [Photos in messages](#photos-in-messages)) |
| `enabled` | no | `false` keeps the target in the config but doesn't run it (see [Disabling a target](#disabling-a-target)). Default `true` |
| `headers` | no | Extra HTTP headers; override the browser defaults. Values may contain `${NAME}` secret placeholders |
| `pagination.max` | with `pagination` | Max number of pages to fetch, `>= 1` (see [Pagination](#pagination)) |
| `pagination.param` | no | Page query parameter name. Default `page` |
| `pagination.item_path` | no | Unfiltered path matching all items on a page, used only to detect the last page. Default `track_path` |
| `guard.confirm_runs` | no | Runs in a row a suspicious result must repeat before it is accepted. Default `2` |
| `guard.max_removed_ratio` | no | Treat a scan as suspicious when more than this share of saved values disappears, e.g. `0.8`. Default `0` (off; only "everything gone" is suspicious) |

The config is validated before anything is fetched. Unknown fields (e.g. a typo like `trak_path`) and invalid values fail the run with a message listing every problem.

### Disabling a target

Set `"enabled": false` to pause a target without deleting it:

```json
{
  "name": "dynamo-tickets",
  "enabled": false,
  "endpoint": "https://fc-dynamo-kyiv.ticketsbox.com/",
  "track_path": ".card:not(.card--archive) .card--content a"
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

With `format` unset (or `auto`) the parser is chosen from the `Content-Type` header:

| Content-Type | Format |
|---|---|
| `text/html`, `application/xhtml+xml` | HTML |
| `application/json`, `text/json`, `*+json` | JSON |
| `application/xml`, `text/xml`, `*+xml` (RSS, Atom) | XML |

Any other type (e.g. `text/plain`, a missing header) fails the run instead of guessing, because a wrong parser silently extracts nothing. Set `format` explicitly for such servers. A JSON body that isn't valid JSON (e.g. a maintenance HTML page) fails too.

## track_path examples (JSON)

`track_path` uses [gjson syntax](https://github.com/tidwall/gjson/blob/master/SYNTAX.md) when the response is JSON. The `#` operator iterates arrays.

Given this API response:

```json
{
  "events": [
    { "id": 1, "event_date": "2026-03-15", "title": "Concert A" },
    { "id": 2, "event_date": "2026-04-01", "title": "Concert B" },
    { "id": 3, "event_date": "2026-05-20", "title": "Workshop C" }
  ]
}
```

| track_path | Extracted values |
|---|---|
| `events.#.event_date` | `2026-03-15`, `2026-04-01`, `2026-05-20` |
| `events.#.id` | `1`, `2`, `3` |
| `events.#.title` | `Concert A`, `Concert B`, `Workshop C` |

For nested structures like `{"data": {"items": [...]}}`, use `data.items.#.field_name`.

See the full [gjson path syntax documentation](https://github.com/tidwall/gjson/blob/master/SYNTAX.md) for advanced queries, filtering, and modifiers.

## track_path examples (HTML)

For HTML, `track_path` is a CSS selector. The tool finds all matching elements and collects their text content. Whitespace is normalized (trimmed, runs of spaces and newlines collapsed to one space), so reindented markup doesn't show up as changes.

Append `@attr` to extract an attribute value instead of text:

| track_path | What it extracts |
|---|---|
| `.title a` | text content of each `<a>` inside `.title` |
| `.title a@href` | `href` attribute of each `<a>` inside `.title` |
| `div[class*=showDate-]@class` | `class` attribute of each matching `<div>` |

**Example — tracking opera schedule on opera.com.ua:**

```html
<div class="right_part">
  <div class="title"><a href="/afisha/madam-batterflay-chio-chio-san-50">Мадам Баттерфлай (Чіо-Чіо-сан)</a></div>
</div>
```

```json
{
  "name": "opera-march",
  "endpoint": "https://opera.com.ua/afisha?month=01-03-2026",
  "track_path": ".right_part .title a"
}
```

**Example — tracking event dates on kontramarka.ua:**

```html
<div class="spoiler showDate-2026-03-05">...</div>
<div class="spoiler showDate-2026-03-06">...</div>
```

```json
{
  "name": "figaro-dates",
  "endpoint": "https://kontramarka.ua/uk/vesilla-figaro-72721.html",
  "track_path": "div[class*=showDate-]@class"
}
```

Extracts `"spoiler showDate-2026-03-05"`, `"spoiler showDate-2026-03-06"`.

**Example — tracking theatre listings on kontramarka.ua:**

```html
<a class="block-info__title" href="...">
  <span itemprop="name">Казки Гофмана</span>
</a>
```

```json
{
  "name": "national-opera-week",
  "endpoint": "https://kontramarka.ua/uk/theatre/nacionalnaa-opera-18.html?page=0&date=week&genre=",
  "track_path": ".block-info__title span[itemprop=name]"
}
```

**Example — only concerts in December on kontramarka.ua (case-insensitive text filter):**

Use the `:matches(regex)` pseudo-class to keep only elements whose text matches a regular expression. `(?i)` makes it case-insensitive, and since the regex is unanchored, any text before or after the word is allowed — so `(?i)концерт` matches "Новорічний концерт", "КОНЦЕРТ до дня Святого Миколая", "Гала-концерт", "Концерту" etc.

```json
{
  "name": "december-concerts",
  "endpoint": "https://kontramarka.ua/uk/theatre/nacionalnaa-opera-18.html?page=0&date=01.12.2026%2C31.12.2026&genre=",
  "track_path": ".block-info__title span[itemprop=name]:matches((?i)концерт)"
}
```

Use `:containsOwn("text")` / `:contains("text")` for a plain case-sensitive substring match instead of a regex. Inside JSON, escape the quotes: `":containsOwn(\"Придбати квиток\")"`.

**Example — Dynamo Kyiv tickets (exclude archived events):**

Archived listings use `card--archive` on the outer card; upcoming events use the same inner markup without that modifier.

```html
<div class="card card--long">
  <div class="card--content"><a href="...">Upcoming match</a></div>
</div>
<div class="card card--long card--archive">
  <div class="card--content"><a href="...">Past match</a></div>
</div>
```

```json
{
  "name": "dynamo-tickets",
  "endpoint": "https://fc-dynamo-kyiv.ticketsbox.com/",
  "track_path": ".card:not(.card--archive) .card--content a"
}
```

Use your browser's DevTools (Inspect Element) to find the right CSS selector for any page.

## track_path examples (XML: RSS, Atom)

For XML, `track_path` and `track_fields` are [XPath](https://developer.mozilla.org/en-US/docs/Web/XML/XPath) expressions. Attributes are selected with XPath's own `@attr` syntax.

```xml
<rss version="2.0"><channel>
  <item>
    <title>Кармен</title>
    <link>https://opera.example/karmen</link>
    <pubDate>Fri, 19 Dec 2026 15:00:00 +0200</pubDate>
  </item>
</channel></rss>
```

| track_path | What it extracts |
|---|---|
| `//item/title` | text of each RSS item title |
| `//item/link` | each RSS item link |
| `//entry/link/@href` | `href` attribute of each Atom entry link |

With `track_fields`, fields are XPaths relative to each match: `"track_path": "//item", "track_fields": ["pubDate", "title"]` gives `"Fri, 19 Dec 2026 15:00:00 +0200 | Кармен"`.

## Pagination

Set `pagination` to scan a paginated listing page by page. The tool requests `page=0`, `page=1`, ... (the `pagination.param` query parameter is overwritten if present in `endpoint`, added otherwise) and merges `track_path` matches from all pages into one set.

Pagination stops when any of these happens:

- the page has no `item_path` items (past the last page)
- the page has exactly the same items as the previous one (site repeats the last page for out-of-range numbers). One exception: a repeat at page 1 is skipped, not treated as the end, because sites numbered from 1 often serve page 1 for `page=0` too
- the request fails (on page 0 this fails the target; later pages give a [partial scan](#safety-guards))
- `pagination.max` pages have been fetched

A page with zero `track_path` matches does **not** stop pagination. That is why `item_path` exists: when `track_path` filters items (e.g. with `:matches(...)`), set `item_path` to the same selector without the filter.

**Example — December concerts on opera.com.ua across all pages:**

```json
{
  "name": "opera-december",
  "endpoint": "https://opera.com.ua/afisha?month=01-12-2026",
  "track_path": ".right_part .title a:matches((?i)концерт)",
  "pagination": { "max": 20, "item_path": ".right_part .title a" }
}
```

**Example — December concerts on opera.com.ua that have tickets on sale:**

Each event block has a `.bay` div with a "Придбати квиток" link when tickets are available:

```html
<div class="right_part">
  <div class="title"><a href="/afisha/karmen-76">Кармен</a></div>
  <div class="bay"><a href="https://widget.mticket.com.ua/...">Придбати квиток</a></div>
</div>
```

Add `:has(...)` to the concert filter, so a title is kept only when its name matches **and** its block contains that link:

```json
{
  "name": "opera-december-on-sale",
  "endpoint": "https://opera.com.ua/afisha?month=01-12-2026",
  "track_path": ".right_part:has(.bay a:containsOwn(\"Придбати квиток\")) .title a:matches((?i)концерт)",
  "pagination": { "max": 20, "item_path": ".right_part .title a" }
}
```

Use `.right_part:has(.bay a)` instead if any link inside `.bay` is enough, regardless of its text.

**Example — all concerts on kontramarka.ua:**

```json
{
  "name": "kontramarka-concerts",
  "endpoint": "https://kontramarka.ua/uk/concert?date=&genre=",
  "track_path": ".block-info__title span[itemprop=name]",
  "pagination": { "max": 30 }
}
```

## Composite records

By default each `track_path` match gives one value (e.g. an event title). The same show on two dates then collapses into a single record, and a new date is never reported. Build each record from several elements instead.

### HTML and XML: `track_fields`

Point `track_path` at the whole item (e.g. the event card) and list the parts to combine in `track_fields` — selectors evaluated **inside each match**. Non-empty values are joined with ` | `.

- Each HTML field supports the `@attr` suffix (XML fields use XPath `@attr`). A bare `@attr` (no selector, e.g. `@data-date`) reads the attribute of the matched container itself.
- A field matching several elements contributes all of them, space-separated.
- A field with no match is skipped; an item with no field values is skipped.
- Relative `href` values in HTML fields become absolute links (`/uk/car_1.html` → `https://auto.ria.com/uk/car_1.html`), so they are clickable in Telegram. Absolute links are not changed.
- Filter on the container with `:has(...)`, since `track_path` now selects the card, not the title.

**Example — opera.com.ua concerts with tickets on sale, one record per performance:**

```html
<div class="item">
  <div class="left_part">
    <div class="date">19/12</div>
    <div class="row row_date">Початок: <b>15:00</b><br />Завершення: <b>17:30</b></div>
  </div>
  <div class="right_part">
    <div class="title"><a href="...">Новорічно-Різдвяний концерт</a></div>
    <div class="bay"><a href="https://widget.mticket.com.ua/...">Придбати квиток</a></div>
  </div>
</div>
```

```json
{
  "name": "opera-december-concerts",
  "endpoint": "https://opera.com.ua/afisha?month=01-12-2026",
  "track_path": ".item:has(.bay a):has(.title a:matches((?i)концерт))",
  "track_fields": [".date", ".row_date b:first-of-type", ".title a", ".bay a@href"],
  "pagination": { "max": 20, "item_path": ".right_part .title a" }
}
```

Extracts, for example:

```
06/12 | 15:00 | Концерт до Дня Святого Миколая | https://widget.mticket.com.ua/...
19/12 | 15:00 | Новорічно-Різдвяний концерт | https://widget.mticket.com.ua/...
```

The start time is included because the same date can repeat too (e.g. two performances on one day). The ticket link makes the record unique per event, but note that a changed link is reported as one value removed and one added. To see edits as `old → new`, set [`item_key`](#tracking-changes-item_key).

### JSON: `track_fields`

Point `track_path` at the array itself (`events`, not `events.#.title`) and list gjson paths relative to each element. Nested objects and arrays work:

| Path | Reads |
|---|---|
| `price.usd` | a field of a nested object |
| `photos.0.url` | a field of the first array element |
| `tags.#.name` | a field of every array element, space-separated |

See [API events with photos](#photos-in-messages) for a full example.

### JSON: gjson multipaths

Without `track_fields`, a gjson [multipath](https://github.com/tidwall/gjson/blob/master/SYNTAX.md#multipaths) builds a composite value per array element.

```json
{
  "events": [
    { "id": 1, "event_date": "2026-12-19", "title": "New Year Gala" },
    { "id": 2, "event_date": "2026-12-20", "title": "New Year Gala" }
  ]
}
```

| track_path | Extracted values |
|---|---|
| `events.#.title` | `New Year Gala` (one record, duplicates collapse) |
| `events.#.{event_date,title}` | `{"event_date":"2026-12-19","title":"New Year Gala"}`, `{"event_date":"2026-12-20","title":"New Year Gala"}` |
| `events.#.{date:event_date,name:title}` | `{"date":"2026-12-19","name":"New Year Gala"}`, `{"date":"2026-12-20","name":"New Year Gala"}` |

**Note:** switching an existing target to a different record format (composite records, other fields) changes the values, so the first run reports every old value as removed and every new one as added. Delete `state/<name>.json` first to avoid that one noisy message. With `item_key`, changing `track_fields` is silent.

## Tracking changes: `item_key`

Without `item_key` the whole record identifies an item, so any edit looks like one record removed and another added. Set `item_key` to the part that never changes, such as an ID, and edits are reported as `old → new`:

```
[mini-kyiv] Changed:
20 100 $ → 20 050 $
70 тис. км → 71 тис. км

MINI Hatch 2018 | 20 050 $ | 71 тис. км | Київ | https://auto.ria.com/uk/auto_mini_hatch_38613607.html
```

Every field in `track_fields` is compared. Changed fields come first, then the current record. An empty value is shown as `—`. With `image_path` a changed item arrives as a photo; items without an image are grouped in the text message under `Changed (N):`.

`item_key` is a list of paths relative to each `track_path` match, with the same syntax as `track_fields`. Paths can point at nested elements, and several paths make a composed key:

| Format | One ID | Nested and composed |
|---|---|---|
| HTML | `["@data-car-id"]` | `[".seller .id", ".car@data-id"]` |
| XML | `["guid"]` | `["guid", "seller/@id"]` |
| JSON | `["id"]` | `["seller.id", "car.vin"]` |

Compose a key when one part isn't unique, e.g. a show ID plus its date. Key parts don't have to be in `track_fields`.

- Every item must have every key part, and two different records on one page must not share a key. Otherwise the target fails with an error and its state is kept, because items would be mixed up.
- Adding, removing or reordering `track_fields` sends nothing: a new field is saved by the next run and compared from then on.
- Changing `item_key` itself makes every item look removed and added. Delete the state file first.

The state file is then an object of fields by key (composed keys are joined with ` | `):

```json
{
  "38613607": {
    ".titleM": "20 050 $",
    ".titleS": "MINI Hatch 2018"
  }
}
```

Targets without `item_key` keep the plain list of values. When you add `item_key` to a target that already has a list, or remove it, the run fails and asks to delete or convert `state/<name>.json`. After deleting it, the next run sends the baseline again.

## Photos in messages

Set `image_path` to receive each new or changed item as a photo with the record as its caption. Items without an image are listed in the usual text message, and so are removed items.

| Format | `image_path` | Example |
|---|---|---|
| HTML | CSS selector inside each `track_path` match, with `@attr` | `.gallery img@data-src` |
| XML | XPath relative to each match | `enclosure/@url` |
| JSON with `track_fields` | gjson path relative to each match | `photos.0.url` |
| JSON without `track_fields` | Name of a key in the `track_path` multipath | `image` with `"track_path": "events.#.{id,title,image}"` |

The first `http(s)` image of each item is used, and relative image URLs are made absolute. Lazy-loading pages often keep the real URL in `data-src` rather than `src`, so check the raw HTML (View Source), not only DevTools.

**The image is not part of the tracked record** and is never saved in `state/`. Sites often serve the same photo from rotating CDN hosts, which would otherwise report every item as removed and added again. In a JSON multipath, the key is removed from the record for the same reason.

**Example — API events with photos:**

```json
{
  "events": [
    {
      "id": 1,
      "title": "New Year Gala",
      "price": { "uah": 500 },
      "image": "/img/gala.jpg",
      "photos": [{ "url": "/img/gala-large.jpg" }]
    }
  ]
}
```

With a multipath, the image key is part of `track_path` and `image_path` names it:

```json
{
  "name": "events-with-photos",
  "endpoint": "https://api.example.com/events",
  "format": "json",
  "track_path": "events.#.{id,title,image}",
  "image_path": "image"
}
```

The caption is `{"id":1,"title":"New Year Gala"}`. To give a nested image a name, write `events.#.{id,title,"image":photos.0.url}` in the multipath (quotes escaped as `\"` inside JSON).

With `track_fields`, the same API gives a readable caption and edits as `old → new`:

```json
{
  "name": "events-with-changes",
  "endpoint": "https://api.example.com/events",
  "format": "json",
  "track_path": "events",
  "track_fields": ["title", "price.uah"],
  "item_key": ["id"],
  "image_path": "photos.0.url"
}
```

The caption is `New Year Gala | 500`. Prefer `track_fields` for new targets. A multipath is enough when only new and removed items matter and raw JSON in messages is fine.

**Example — MINI cars in Kyiv on auto.ria.com:**

```json
{
  "name": "mini-kyiv",
  "endpoint": "https://auto.ria.com/uk/search/?search_type=1&...",
  "format": "html",
  "track_path": "a.product-card:has(.grid-wrapper > div:nth-child(4) span:containsOwn(\"Київ\"))",
  "track_fields": [".titleS", ".titleM", ".grid-wrapper > div:nth-child(1)", ".grid-wrapper > div:nth-child(4)", "@href"],
  "item_key": ["@data-car-id"],
  "image_path": ".product-card-gallery img@data-src",
  "pagination": { "max": 2, "item_path": "a.product-card@href" }
}
```

A new car arrives as its photo with this caption:

```
[mini-kyiv] Added:
MINI Hatch 2019 | 17 000 $ | 40 тис. км | Київ | https://auto.ria.com/uk/auto_mini_hatch_32983796.html
```

The city filter in `track_path` is needed because the site fills up the results with cars from other cities, even when the search is limited to Kyiv.

When a seller changes the price, title or mileage, the car arrives as a `Changed` photo with the old and new values (see [Tracking changes](#tracking-changes-item_key)). A car moved to another city no longer matches the filter and is reported as removed. Only the dollar price is tracked: for cars priced in dollars, the hryvnia price follows the exchange rate and would change all the time. The opposite also happens: a car priced in hryvnia gets a slightly different dollar price when the rate moves, and that is reported.

## Safety guards

The saved state is the only memory of what was already reported, so the tool refuses to overwrite it with results that look broken:

- **Fetch failure** — the state is kept, the error is sent to Telegram, and the next scheduled run simply tries again. There are no in-run retries; the schedule is the retry.
- **Telegram failure** — the state is saved only after every message was delivered, including the baseline of the first run. If sending fails, the next run sends all of the changes again, so messages that did go out may repeat.
- **Suspicious result** — when every saved value disappears at once (or more than `guard.max_removed_ratio` of them), that usually means a broken selector, a changed layout or a block page, not real removals. With `item_key`, a field that had values and is now empty in every item is suspicious too. The state is kept, one warning is sent, and the result is written to `state/<name>.pending.json`. Only when the same result repeats `guard.confirm_runs` runs in a row (default 2) it is accepted and reported as real changes. If the page recovers in between, the pending result is dropped.
- **Partial scan** — when a page after the first one fails, values on the unfetched pages would look removed. The tool reports only **added** and **changed** items and saves the union of old and new. If a field is empty in every fetched item, the target fails and the state is kept. On a first run (no state yet) nothing is saved.
- **Response size** — bodies above 10 MB fail the target instead of being cut, since a truncated page would look like removals.

## Requests and blocking

Requests carry a Chrome-like header set (`User-Agent`, `Accept`, `Accept-Language`, `Sec-Fetch-*`, `sec-ch-ua*`) and a cookie jar, so cookies set by the first page are sent with the following ones. This passes basic WAF rules that block Go's default client. Any header in a target's `headers` overrides the default.

Cloudflare Bot Management checks the TLS fingerprint and runs a JavaScript challenge, which headers can't pass. Such responses (`cf-mitigated: challenge`) fail with a clear "cloudflare challenge" error. GitHub Actions runners use datacenter IPs that Cloudflare often flags; running from a home IP may work where Actions doesn't.

## Telegram messages

Messages are prefixed with the target name, e.g. `[opera-december-concerts] State changed: ...`. Long change lists are split into several messages marked `(1/3)`, `(2/3)`, ... instead of being truncated. Link previews are disabled.

The first run of a target sends `First run, baseline of N values` followed by all items. Delete `state/<name>.json` to get this list again.

With `image_path`, each new or changed item is a separate photo message, and Telegram downloads the image from its URL. If Telegram refuses the image (HTTP 400) or the caption is too long, the same text is sent with the image URL instead.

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
| `target.go` | Config model, defaults, validation |
| `config.go` | Load `targets.json`, resolve and mask secrets |
| `fetch.go` | HTTP requests, browser headers, format detection |
| `paginate.go` | Single-page and paginated scans |
| `extract.go`, `extract_formats.go` | Building records and keys; reading values from HTML, JSON and XML |
| `changes.go` | Diff of added, removed and changed items, and its messages |
| `tracker.go`, `guard.go` | Per-target flow and safety guards |
| `state.go` | Atomic state file read/write |
| `notify.go` | Message splitting, Telegram |

### Run tests

```bash
go test ./...
```

Unit tests cover config parsing and validation (including the committed `targets.json`), extraction (HTML selectors, `track_fields`, gjson paths, XPath), format detection, item keys and change messages, the state file, the safety guards, Telegram messages, and pagination against a local `httptest` server — no network needed.

`cmd/approve` and `cmd/notifications` are separate helper scripts, run with `go run ./cmd/approve` / `go run ./cmd/notifications`.

### Linting

Static analysis uses [golangci-lint](https://golangci-lint.run/) v2 (config in `.golangci.yml`): correctness (`govet`
incl. `fieldalignment` struct padding and `shadow`, `staticcheck`, `errcheck`), efficiency (`prealloc`, `perfsprint`, `gocritic`), style/modern Go (`revive`, `modernize`, `intrange`), security (`gosec`, `noctx`) and formatters (`gofumpt`, `goimports`).

```bash
golangci-lint run      # lint
golangci-lint fmt      # auto-format
```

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

## Running on GitHub Actions

This repo includes a workflow at `.github/workflows/poll.yml` that polls and commits `state/` back to the repo. It runs:

- on a schedule
- when `targets.json` or `poll.yml` changes on `main`, so a configuration change takes effect right away
- manually (see [Run manually](#run-manually))

Poll doesn't run tests or wait for CI. It validates `targets.json` before fetching anything, and reports a mistake to Telegram as `Bad config: ...`.

### Setup

1. Fork this repository
2. Edit `targets.json` with your targets
3. Go to **Settings > Secrets and variables > Actions**
4. **Secrets** tab: add `TELEGRAM_BOT_TOKEN`, `TELEGRAM_CHAT_ID`, and `TARGET_SECRETS` if `targets.json` uses `${...}` placeholders
5. **Variables** tab (optional): `TARGETS_FILE`, `KEEPALIVE_DAYS`
6. The workflow will start running on schedule automatically

State is committed even when some target failed, so the other targets keep their progress.

### Keepalive

GitHub disables scheduled workflows in repositories without activity for 60 days, and state commits only happen when something changes. When the last commit is older than `KEEPALIVE_DAYS` (variable, default 14), the workflow pushes an empty `keepalive` commit.

### Adjust the schedule

Edit `.github/workflows/poll.yml` and change the cron expression:

```yaml
on:
  schedule:
    - cron: '17 */4 * * *'  # every 4 hours, at minute 17
```

Prefer an off-minute (like `17`) over `0`: top-of-hour schedules are GitHub's busiest slot and get delayed or dropped.

Common schedules:

| Cron expression | Frequency |
|---|---|
| `*/30 * * * *` | Every 30 minutes |
| `0 * * * *` | Every hour |
| `0 */3 * * *` | Every 3 hours |
| `0 */6 * * *` | Every 6 hours |
| `0 0 * * *` | Once a day at midnight |

Note: GitHub Actions cron has a minimum interval of 5 minutes and may experience delays of several minutes.

### Run manually

Click **Actions > Poll endpoint > Run workflow** to trigger a run at any time, regardless of the schedule.

### Disable the schedule

Either:

- **Disable the workflow**: Actions > Poll endpoint > three-dot menu > Disable workflow
- **Remove the schedule trigger**: delete the `schedule` block from `poll.yml`, keeping `push` (configuration changes) and `workflow_dispatch` (manual runs)

## Migrating from the env-variable setup

Earlier versions were configured with `TARGET_ENDPOINT`, `TRACK_PATH`, `TRACK_FIELDS`, `PAGE_MAX`, `PAGE_PARAM`, `PAGE_ITEM_PATH`, `REQUEST_HEADERS` and stored state in `last_response.json`. These are no longer read:

1. Move each setting into a `targets.json` entry (`TARGET_ENDPOINT` → `endpoint`, `TRACK_PATH` → `track_path`, `PAGE_*` → `pagination.*`)
2. `git mv last_response.json state/<name>.json` to keep the reported history
3. Delete the old variables and secrets in GitHub

Whitespace in HTML values is now normalized. If old values contained line breaks or repeated spaces, expect one run reporting them as removed and re-added.
