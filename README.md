# lightbot

Telegram bot that shows the DTEK Kyiv-region (Київщина, [dtek-krem.com.ua](https://www.dtek-krem.com.ua/ua/shutdowns))
power outage schedule for your queue (or address) and tells you when it changes. The bot speaks English, Ukrainian
and Russian: it picks the language of your Telegram app automatically, and `/language` switches it at any time. Source
data (addresses, DTEK's outage kinds and announcement banner) stays in Ukrainian in every language.

Not affiliated with DTEK.

## Setup

1. Create a bot with [@BotFather](https://t.me/BotFather) (`/newbot`) and copy the token.
2. Create `.env`:
   ```sh
   cp .env.example .env
   # edit .env: TELEGRAM_BOT_TOKEN=123456:ABC...
   ```
3. Start:
   ```sh
   docker compose up -d --build
   docker compose logs -f
   ```
   Data (bbolt database) lives in the named volume `lightbot-data` mounted at `/data`.

The bot uses long polling, so it needs outbound HTTPS only — no inbound port, no webhook.

### Schedule source

| `SCHEDULE_SOURCE` | Data | Address picker |
|---|---|---|
| `mirror` (default) | [Baskerville42/outage-data-ua](https://github.com/Baskerville42/outage-data-ua) `data/kyiv-region.json` — a **third-party community repository** that republishes DTEK's schedule JSON about every 10 minutes | no — users pick their queue (1.1…6.2); the bot links to the DTEK site to look the queue up by address |
| `dtek` | the DTEK site directly | yes (settlement → street → house), plus current emergency outages per address |

The mirror is not run by DTEK or by this project: it may lag, change format or disappear. If its
`lastUpdated` is older than 45 minutes or its `lastUpdateStatus.ok` is false, the live message gets the
footer `⚠️ Data may be outdated`. The mirror is fetched with conditional requests (ETag), so an
unchanged file costs a `304`.

The DTEK site currently answers plain HTTP clients with an anti-bot challenge (see below), which is why
`mirror` is the default. Users who saved an address in `dtek` mode keep working in `mirror` mode with
their stored queue (it is just no longer refreshed per address).

Without Docker: `make run` (Go 1.27+, reads `.env`), or `make build` and run `bin/lightbot`.

### Configuration (env)

| Variable | Default | Meaning |
|---|---|---|
| `TELEGRAM_BOT_TOKEN` | — (required) | BotFather token |
| `DATA_DIR` | `./data` (`/data` in Docker) | database directory |
| `POLL_INTERVAL` | `5m` | source poll interval (min `1m`, +0..20% jitter, never shorter) |
| `SCHEDULE_SOURCE` | `mirror` | `mirror` or `dtek` (see above) |
| `MIRROR_URL` | `https://raw.githubusercontent.com/Baskerville42/outage-data-ua/main/data/kyiv-region.json` | mirror file (`mirror` mode) |
| `DTEK_BASE_URL` | `https://www.dtek-krem.com.ua` | DTEK site (`dtek` mode) |
| `HTTP_USER_AGENT` | `lightbot/<version> (+telegram bot)` | User-Agent sent to DTEK / the mirror |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` (JSON logs to stdout) |
| `TELEGRAM_API_URL` | — | custom Bot API server |

## Usage

| Command | |
|---|---|
| `/start` | set up the bot (queue pick, or address wizard in `dtek` mode) or resume after blocking it |
| `/address` | `mirror` mode: change queue; `dtek` mode: change address (settlement → street → house) |
| `/schedule` | show the schedule again at the bottom of the chat |
| `/language` | choose the bot language (English, Українська, Русский) |
| `/stop` | delete your data |
| `/help` | help |

Typing any text outside the wizard also brings the schedule message to the bottom. A queue can be typed as `3.1`,
`черга 3.1`, `queue 3.1` or `очередь 3.1`.

### Languages

- On first contact (and on every `/start`) the bot uses your Telegram app language: Ukrainian (`uk`), Russian (`ru`),
  anything else English.
- `/language` shows a picker; a language chosen there sticks (it is no longer changed by `/start` or the app
  language). Switching quietly re-renders the schedule message in place — no notification.
- The command menu (`/` button) follows the Telegram app language, which may differ from the language chosen in the
  bot.

## How updates work

The chat keeps **one live schedule message**, always the last one from the bot:

- When your schedule **really changes** (new or cancelled outages for the rest of today or tomorrow,
  tomorrow's schedule published, an emergency outage at your address starts or ends), the bot sends a
  **new message with a notification**. Its first line summarises the change, e.g.
  `⚡ Schedule changed: power off 17:00–22:00`. The previous message is deleted (or, if Telegram
  doesn't allow it, replaced with a short "outdated" note).
- Otherwise the message is **edited silently** in place: the current status ("Power is off — until 22:00")
  is refreshed at every :00/:30 and after each poll. No minute countdowns, so no pointless edits.
- DTEK's announcement banner (in Ukrainian, e.g. "Шановні клієнти!", about emergency outages during which the schedule does
  not apply) is shown as a `📢` block under the status line when the source provides it (`mirror` mode:
  the mirror's `attention.text`). It is region/district-level text, not specific to your address or
  queue, and is **display-only**: it appearing, changing or disappearing never sends a notification,
  only a silent edit.
- Buttons: 🔄 refresh, 📍 change queue/address, 🔔/🔕 — when muted, changes are applied as silent edits.

The bot polls its source every 5 minutes (like the DTEK site itself); in `dtek` mode it also refreshes
each saved street at most once per cycle (about 1 request/second). It keeps the last good schedule in its database, so a restart neither
blanks schedules nor re-sends notifications.

## DTEK bot protection

The DTEK site may sit behind an anti-bot service (Incapsula). lightbot is a plain, honest HTTP client:
it identifies itself with its own User-Agent and **does not try to bypass** any protection (no headless
browser, no challenge solving, no fingerprint spoofing, no proxies). If DTEK answers with a challenge or
an unusable response:

- the last known schedule keeps being shown; after more than 2 failed polls the message gets a footer
  `⚠️ Data may be outdated` (the same applies when the mirror is unreachable in `mirror` mode);
- polling backs off exponentially up to 30 minutes and recovers automatically;
- if this happens during address setup, the bot offers to **pick the queue manually** (1.1…6.2); the
  schedule appears as soon as DTEK data is available again.

If DTEK blocks the server permanently, the bot cannot show fresh data — that is by design.

## Development

```sh
make test   # go test -race ./...
make lint   # gofmt + go vet
```
Tests use `httptest` servers and fakes only; they never contact DTEK, the mirror or Telegram. See `CLAUDE.md` for
architecture notes.

### Releases

Pushing a semver tag publishes a multi-arch (amd64, arm64) image to GitHub Container Registry
(`.github/workflows/release.yml`, which runs lint and tests first):

```sh
git tag v1.2.3 && git push origin v1.2.3   # -> ghcr.io/exemory/lightbot:1.2.3 and :latest
```

Run a single instance per bot token: Telegram long polling and the bbolt database both allow only one consumer.
Keep `DATA_DIR` on persistent storage; it holds the users and their live-message state.
