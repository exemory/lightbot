# lightbot

Telegram bot (Go, module `lightbot`) that shows the DTEK Kyiv-region (dtek-krem.com.ua) power outage
schedule for a user's queue/address and notifies on real schedule changes. Two schedule sources
(`SCHEDULE_SOURCE`): `mirror` (default; third-party community GitHub mirror of DTEK's schedule JSON,
per-queue only, no address directory) and `dtek` (the site directly; schedules + address directory). Bot UI text is
English (default), Ukrainian or Russian (`internal/i18n` catalog, per user); source data stays Ukrainian in every UI
language and is never translated (DTEK banner `Snapshot.Notice`, city/street/house names,
DTEK outage kind strings); logic matching Ukrainian source text ("Стабілізаційн…" kind, `вул.`/`м.` prefixes,
"черга 3.1" input; `queue`/`очередь` prefixes are accepted too, in any UI language) is kept. Code, comments and docs
are English.

## Commands
```
make build      # bin/lightbot (CGO off, -trimpath, version via ldflags)
make test       # go test -race ./...
make lint       # gofmt check + go vet
make run        # go run with .env loaded
make docker     # docker build (Dockerfile: golang:1.27-alpine -> distroless static nonroot)
docker compose up -d --build
```
Release: push tag `vX.Y.Z` -> `.github/workflows/release.yml` (lint, test, then multi-arch push of
`ghcr.io/exemory/lightbot:X.Y.Z`; the Dockerfile cross-compiles via `BUILDPLATFORM`/`TARGETARCH`, no QEMU).
Deployment manifests live in the homelab repo, not here. One instance per token (long polling + bbolt lock).

Done = `gofmt -l .` empty, `go build ./... && go vet ./... && go test -race ./...` green, `go mod tidy` no diff.

## Package map
- `cmd/lightbot` — wiring by `SCHEDULE_SOURCE` (logs the active source), slog JSON logs, `signal.NotifyContext` shutdown, store closed last.
- `internal/config` — env config (`TELEGRAM_BOT_TOKEN` required; `DATA_DIR`, `POLL_INTERVAL`, `SCHEDULE_SOURCE` mirror|dtek, `MIRROR_URL`, `DTEK_BASE_URL`, `HTTP_USER_AGENT`, `LOG_LEVEL`, `TELEGRAM_API_URL`). `config.Version` set via ldflags.
- `internal/i18n` — pure: `Lang` (`EN` default, `UK`, `RU`; `All`), `Parse` (Telegram `language_code` -> Lang, `ua` alias, unknown => EN), `Normalize` (stored value, ""/unknown => EN), `Valid`, and `Catalog` (one struct of strings/format funcs per language; every user-visible bot string lives here, incl. native names for the picker). A reflection test fails on any empty entry, so a missing translation cannot ship.
- `internal/schedule` — pure domain: half-hour slots, `Snapshot.Days` (`Snapshot.SourceStale` = source says its data lags; `Snapshot.Notice` = source announcement banner, display-only), `Intervals`, `StatusAt`, `Fingerprint`/`FingerprintChanged`, `Diff` -> `Change` (+ `WithOutage`). No I/O. Embeds tzdata; all dates Kyiv.
- `internal/dtek` — honest HTTP client: `Snapshot`, `Cities`, `Streets`, `Houses`; `ErrBlocked`, `ErrNotFound`. `ParseSchedule(fact, preset)` is the shared fact/preset decoder (also used by `mirror`).
- `internal/mirror` — honest HTTP client for the community mirror JSON (`regionId`, `lastUpdated`, `fact`, `preset`, `attention`, `lastUpdateStatus`): `Snapshot` only; ETag/If-None-Match (304 => last snapshot), 2 MiB limit, 2 transient retries; all failures wrap `ErrUnavailable`. `SourceStale` when `lastUpdated` > 45m old/missing or `lastUpdateStatus.ok` false. `Notice` = trimmed `attention.text` (null/missing/odd shape => "", never an error). Fixture `testdata/kyiv-region.json` is a trimmed real sample.
- `internal/store` — bbolt (`users`, `cache` buckets), JSON values. `Update` = existing users only (`ErrNotFound`), `Upsert` creates. `SaveSnapshot`/`LoadSnapshot`. `User.Lang`/`User.LangManual` are omitempty (old records load with "" = English).
- `internal/render` — pure HTML rendering in `View.Lang` (`Live`, `ChangeLine(lang, …)`, `Notification`, `StaleStub(lang)`, `StaleFooter(lang)`, `QueueLabel(lang, …)`, `Escape`); dates `dd.mm`, 24h times in all languages; golden tests in `testdata/` (`<name>.golden` = English, `<name>.uk.golden`, `<name>.ru.golden`).
- `internal/bot` — Telegram layer: `Sender` interface (+ `TelegramSender` adapter over `github.com/go-telegram/bot`, fakes in tests), commands, address wizard, live-message manager (`Sync`). `Directory` is optional (nil interface in mirror mode): the wizard is then only the 12-button queue pick with a link to the DTEK site for queue lookup; `/address` and 📍 mean "change queue"; help/commands/button label adapt. `/language` picker (`lang:<code>` callbacks); handlers get the chat's language via context (`detectLang` in `HandleUpdate`), the live message always renders from the stored `User.Lang`. `RegisterCommands` calls `setMyCommands` without a language code (English) and with `uk`/`ru`.
- `internal/watcher` — poll loop, houses refresh (only with the optional `Config.Houses`; skipped in mirror mode, stored groups used), `Decide` (notify vs silent edit), half-hour re-render ticker, snapshot cache, backoff.

## Hard rules
- NO bot-protection bypass in the DTEK client: no headless browser, challenge solving, TLS/browser fingerprint spoofing or proxy rotation. Honest User-Agent `lightbot/<version> (+telegram bot)`. Challenge => `ErrBlocked`, callers degrade.
- Never make live HTTP requests to DTEK, the mirror or api.telegram.org from tests/dev; use `httptest` and fakes. Base URLs are injectable.
- The mirror is third-party: treat it as untrusted/unstable (size limit, strict decode, staleness flag); never bypass DTEK protection to replace it.
- Fetch current docs (Context7) before using a third-party API; do not rely on memory.
- No secrets in the repo (token only via env / `.env`, which is git- and docker-ignored).
- Keep time injectable (`Now func() time.Time`) in bot and watcher.

## DTEK API notes
- `GET /ua/shutdowns`: HTML with csrf meta, cookies, and inline `DisconSchedule.streets/preset/fact = <json>` assignments (parsed with `json.Decoder` at the offset; PHP may send `[]` for empty objects).
- `fact.data[<unix Kyiv midnight>][GPVx.y]["1".."24"]` = hour states (`yes/no/first/second/maybe/mfirst/msecond`), the actual schedule; `preset` = weekly "possible" schedule, used only for days without fact.
- `POST /ua/ajax` (csrf header + cookies): `getHomeNum` (house -> groups + current outage), `checkDisconUpdate` (cheap poll; `fact` present only when newer), `getStreets`.
- `checkDisconUpdate` with `result:false` = nothing new (the site's JS ignores it): keep the snapshot. Session expiry = HTTP 400/403 or non-JSON body -> one page re-bootstrap; challenge -> `ErrBlocked`.

## Live-message UX rules (bot.Sync / watcher.Decide)
1. One live schedule message per chat, always the last bot message.
2. Real change (fingerprint of today's remaining + tomorrow's fact slots and publication horizon, compared with `FingerprintChanged`, never `==`; or emergency outage start/end) => NEW message with notification, first line = change summary; then delete the old one, or edit it to `render.StaleStub` without keyboard if deletion fails.
3. Otherwise silent `editMessageText` in place, only when text differs from `LiveText`; "message is not modified" = success. No minute countdowns (edits only at :00/:30 and on polls).
4. "message to edit not found" => send a new one silently.
5. 403 => `Blocked=true`, `Notify=false`, drop `LiveMsgID`; nothing is sent until `/start`.
6. Per-chat serialization (chat locks around every handler and `Sync`), global ≤25 msg/s, honour `retry_after` on 429.
7. Keyboard: 🔄 refresh (toast), 📍 address wizard, 🔔/🔕 (muted => changes applied by silent edit).

## Design decisions worth keeping
- `User.Fingerprint` = fingerprint of what the live message currently shows (updated on every render); an empty stored fingerprint is a silent baseline. Restart: the cached snapshot is loaded, so unchanged data never notifies.
- Diff/notification text uses the previous snapshot with the user's previous groups; zero diff with a changed fingerprint => generic "⚡ Schedule updated".
- Watcher writes go through `store.Update` (never resurrects a user who sent /stop); house data is discarded if the user's address changed meanwhile.
- Wizard state is persisted (`User.Wizard`); callback data `w:<nonce>:<idx>` keeps under 64 bytes and stale buttons are detected by nonce. DTEK blocked/unavailable during the wizard => manual queue pick (address empty, groups set).
- Data is flagged stale (source-neutral footer `render.StaleFooter`) after more than 2 failed poll cycles or when `Snapshot.SourceStale`; `dtek.ErrBlocked` and `mirror.ErrUnavailable` back off exponentially up to 30m. Poll jitter only adds (+0..20%), so the source is never polled more often than `POLL_INTERVAL`.
- `Snapshot.Notice` (DTEK's region/district-level "Шановні клієнти!" banner, e.g. emergency outages; mirror `attention.text`, empty in dtek mode) is rendered as a `📢 <i>…</i>` block after the status lines (blank lines collapsed, capped at `render.MaxNoticeRunes`). Display-only: never part of `Fingerprint`/`Diff`/`Decide`, so a banner change is only a silent edit. Not per address/queue.
- Language: on every user update, a user without a stored `Lang` gets `i18n.Parse(from.language_code)`; `/start` re-detects unless `LangManual`; `/language` sets `Lang` + `LangManual=true` (never auto-overwritten); an empty `language_code` never changes a stored language. A language switch is a silent `editMessageText` of the live message (picker deleted, or edited to a confirmation if it can't be), never a notification: the fingerprint is slot-based, only `LiveText` changes. The command menu follows the Telegram app language, not the stored choice (accepted; no per-chat scopes).
- Users saved with an address in dtek mode keep working in mirror mode (stored groups, no refresh); a persisted address wizard step restarts as the queue pick.
