# transit-monitor

[![CI](https://github.com/aldeeian/transit-monitor/actions/workflows/ci.yml/badge.svg)](https://github.com/aldeeian/transit-monitor/actions/workflows/ci.yml)

Real-time delay & disruption monitor for Calgary Transit, built on the City of
Calgary's public GTFS-Realtime feeds (refreshed every 30s, no API key).

It answers "when should I leave?" for a saved trip, using live bus positions
where there are any, and offers a backup plan when the usual route is late,
closed or cancelled. Underneath, it turns service alerts into
plain-language disruptions you can read, filter by route, and subscribe to by
email — plus a per-route history so you can see which lines are disrupted most.
A single Go binary polls the feed, persists normalized events to Postgres,
serves a read-only JSON API, and emails subscribers; a Next.js dashboard reads
the API.

**Live demo:** [dashboard](https://transit-monitor.vercel.app) · [API health](https://transit-monitor.onrender.com/api/health)

![When to leave, with a backup plan](docs/img/dashboard.png)
*Shown with sample data.*

See [SECURITY.md](SECURITY.md) for how it is protected.

> The live demo runs on free tiers (Render + Supabase). If the dashboard shows
> `STALE`/`OFFLINE` or the API is slow on the first hit, the backend is waking
> from idle — give it ~30–60s and refresh. See [Reliability](#reliability).

## Architecture

A single Go binary runs four jobs off one 30-second poll loop: it fetches
and decodes the GTFS-RT service-alerts feed, persists normalized disruption
events to Postgres, serves a read-only JSON API, and emails subscribers when a
new disruption hits one of their routes. A Next.js dashboard reads the API.

| Component | Stack | Hosting |
|---|---|---|
| Poller + API + notifier | Go (one binary) | Render (Docker) |
| Database | Postgres | Supabase |
| Dashboard | Next.js + TypeScript | Vercel |
| Email | Resend HTTP API | — |

## Running locally

```
go run ./cmd/devdb           # local Postgres on :5433, zero install (data in .devdb/)
go run ./cmd/ingest -db "postgres://postgres:postgres@127.0.0.1:5433/transit?sslmode=disable"
go run ./cmd/ingest          # stdout-only mode, no DB
go run ./cmd/ingest -once    # single poll, then exit
go run ./cmd/dbstats         # row counts sanity check
go run ./cmd/dumpalert -n 2  # debug: dump raw feed entities as prototext
go test ./...                # includes integration tests vs a real embedded Postgres
go test ./... -short         # unit tests only, skips embedded Postgres
```

`-db` also reads `DATABASE_URL`; empty means stdout-only. Run the dashboard
with `cd dashboard && npm install && npm run dev` (set `NEXT_PUBLIC_API_URL`
to point at the API; default `http://127.0.0.1:8080`).

## Data pipeline

A Go service polls the Service Alerts feed, decodes the protobuf, normalizes
each alert into a structured event, and diffs it against durable state in
Postgres — so only genuinely new/updated/resolved alerts produce events, and
restarts never re-alert on known alerts.

- `alerts` — current state per alert ID, upserted; `resolved_at` is set when an
  alert leaves the feed and cleared if it reappears.
- `alert_events` — append-only history (`new` / `updated` / `resolved`), one
  row per real state transition; powers per-route history.
- Idempotency comes from diffing against fingerprints loaded from the DB, not
  memory; the poller only advances its diff state after a successful commit, so
  a failed write retries next tick instead of dropping events.
- Nil routes/stops from sparse alerts are coalesced to empty arrays (the live
  feed really does send route-less alerts).

## API

With `-db` set (and not `-once`), the binary serves a read-only JSON API
(default `127.0.0.1:8080`, `-listen` to change):

| Endpoint | Returns |
|---|---|
| `GET /api/health` | poller liveness — 200 while the last successful poll is < 3 intervals old, else 503 |
| `GET /api/disruptions[?route=N]` | active disruptions, newest first |
| `GET /api/routes?days=N` | per-route summary: active now + new disruptions in window |
| `GET /api/routes/{route}/history?days=N` | daily new-disruption counts + event log (`days` clamped 1–90, default 14; non-numeric `days` is a 400) |
| `POST /api/subscribe` | start a double-opt-in email subscription (rate-limited per IP and per email) |
| `GET /api/verify` · `GET /api/unsubscribe` | confirm / cancel a subscription via emailed token link |

## Trip planner

`internal/planner` answers "when should I leave, and what if my bus is out?".

- **Schedule:** the city's GTFS zip (about 2.5 million stop times) is streamed
  into flat arrays at startup and reloaded daily; the whole process stays near
  110 MB. No database is involved.
- **Search:** round-based (RAPTOR) over up to four rides, with walking to,
  between and from stops. A change has to save five minutes to be worth making.
  Checked against a separate brute-force connection scan on 150 random trips.
- **Live times:** trip updates are matched to a specific run of a specific day,
  and are only used if they are plausible for it. This matters because of the
  date bug below. Fetched on demand, at most every 30 seconds.
- **Closures:** stops an alert says are closed are not used for that route,
  including ones named only in the alert text.
- **Backup:** the search is repeated without any route the first answer uses.
- **Privacy:** saved trips live in the browser. The plan request is a POST, so
  locations stay out of URLs, and nothing about it is stored.

| Endpoint | Returns |
|---|---|
| `GET /api/places?q=chinook` | stations and stops matching a name or number |
| `POST /api/plan` | `{"from":{"lat","lon"},"to":{"lat","lon"},"walk_min":5,"arrive_by":"08:30"}` gives best, backup and next trips, and what is wrong with the normal one |

## Dashboard

Below the trip planner, add the routes you ride (saved in your browser,
no account) to see whether each one has an alert.
Below that is the whole city, worst first, split into what is in effect now and
what starts later. Each route has its own shareable page with 30 days of
history. All times are Calgary time wherever the reader is. The page says when
the data was last checked and warns when it is out of date. "No alerts" is
never worded as "on time", because the alerts feed can't know that.

## Design decisions

- **Idempotent, restart-safe diffing.** New/updated/resolved events are computed
  by diffing each poll against fingerprints loaded from Postgres, not in-memory
  state, and the poller only advances its diff cursor after the write commits.
  A crash or redeploy mid-poll re-reads the same DB state and produces no
  duplicate or dropped events — verified by restarting a fresh process against a
  seeded DB and asserting zero new rows.
- **Health endpoint fails loud.** `GET /api/health` returns **503** (not 200)
  once the last *successful* poll is older than 3 poll intervals, so a silently
  dead ingester surfaces to uptime monitoring and to the dashboard's health
  strip instead of serving stale data as if it were fresh.
- **Abuse limits on subscribe.** The subscribe endpoint sends email, so it's
  rate-limited **20 requests/hour per IP, 3/day per email address and 60/day
  overall** (in-memory sliding window), on top of double opt-in. Behind Render
  the client IP comes from `CF-Connecting-IP`; the first `X-Forwarded-For` entry
  can be forged there.
- **Load doesn't follow traffic.** Responses are cached in memory for 10 seconds,
  gzipped, and revalidated with ETags, so 10 or 1,000 open tabs cost the database
  the same handful of queries a minute. Hidden tabs stop polling.
- **A database outage isn't fatal.** At startup the app keeps retrying for as
  long as it takes instead of exiting, and trip planning works meanwhile.
- **A feed blip isn't news.** If most alerts vanish in one poll, the poller waits
  up to 10 polls before believing it. Otherwise one empty response would resolve
  everything and then email every subscriber again when the feed came back.
- **Headlines are derived, fingerprints are not.** Improving the headline rule
  refreshes stored text without logging fake "updated" events.
- **NULL-safe ingestion.** The live feed sends route-less/stop-less alerts;
  nil slices are coalesced to empty arrays so they don't violate `NOT NULL`.
  This bug is pinned by a regression test (`store_test.go`,
  `TestUpsertSubscriptionNilRoutes`).

## Reliability

The live demo is intentionally on free tiers, which has two consequences worth
knowing:

- **Render free web service sleeps after 15 idle minutes.** The first request
  after idle cold-starts the container (~30–60s). An [UptimeRobot](https://uptimerobot.com)
  monitor pinging `/api/health` every 5 minutes keeps it warm *and* doubles as
  alerting, because the endpoint returns 503 when the poller goes stale.
- **Supabase free projects pause after ~7 days of inactivity.** While paused the
  app can't reach Postgres and the API is down until the project is restored
  from the Supabase dashboard. A paid instance (either side) removes both
  behaviors.

## Email alerts

- Subscribe with an email + routes → **double opt-in**: a confirmation email
  with a link to a page with a confirm button. Opening the link changes nothing
  by itself, since mail scanners open links too. Changing the routes of a
  confirmed address needs a signed link sent to that address, and the current
  alerts keep running until it is used.
- The notifier runs on the poll cadence (no second poller): new `alert_events`
  rows are matched to verified subscriptions by route overlap and claimed + sent
  in a single transaction (`notifications_sent` log) — a restart mid-batch can't
  duplicate, a failed send retries next pass.
- Each subscriber gets one email per pass covering all their new alerts. Alert
  emails stop at `EMAIL_DAILY_LIMIT` a day (default 80), most serious first, and
  the rest wait for the next UTC day unless the alert ends first.
- New subscribers don't get the existing backlog (events predating verification
  are excluded). Every email has an unsubscribe link (no login).
- Sender: Resend when `RESEND_API_KEY` is set (free tier: 3k/month, 100/day;
  unverified domains can only send to your own account email); otherwise dev
  mode writes `.html` files to `-outbox` (default `.outbox/`).
- `go run ./cmd/simulate -routes 999` injects a synthetic disruption to test
  the pipeline end to end.

## Deployment

Deploy config lives in `render.yaml` (blueprint) and `Dockerfile` (distroless
static build). Environment variables:

- `DATABASE_URL` — Postgres connection (use Supabase's **session pooler** on
  :5432; the free Render tier is IPv4-only and Supabase's direct host is IPv6).
- `RESEND_API_KEY` — enables real email sending.
- `PUBLIC_URL` — the API's public base URL, used in email verify/unsubscribe links.
- `DASHBOARD_URL` — the dashboard base URL, used in "view status" email links.
- `TRUST_PROXY` — `true` behind a reverse proxy, so rate limits see the real client IP.
- `EMAIL_DAILY_LIMIT` — alert emails per UTC day (default 80, 0 = no limit).
- `PORT` — read automatically when the platform provides it.

A free Render web service sleeps after 15 idle minutes; an UptimeRobot ping on
`/api/health` keeps it warm and doubles as alerting (the endpoint returns 503
when the poller goes stale). A paid instance removes the cold start.

## Feed URLs

| Feed | Socrata dataset | URL |
|---|---|---|
| Service Alerts | `jhgn-ynqj` | https://data.calgary.ca/download/jhgn-ynqj/application%2Foctet-stream |
| Trip Updates | `gs4m-mdc2` | https://data.calgary.ca/download/gs4m-mdc2/application%2Foctet-stream |
| Vehicle Positions | `am7c-qe3u` | https://data.calgary.ca/download/am7c-qe3u/application%2Foctet-stream |

## Calgary feed quirks (learned from live data)

- `header_text` is always present but **empty** — the real content is in
  `description_text` as raw HTML. It's stripped to plain text with a headline
  synthesized from the first sentence.
- The proto `effect` field is unset; the true effect is embedded in the
  description HTML as `<div data-effect="DETOUR"></div>`. It's extracted, but an
  explicitly set proto effect still wins.
- Trip updates have no service date, and in the evening every predicted time is
  **exactly 24 hours too late** (the local time is paired with the UTC date). On
  the evening of 2026-12-21 that was about 96% of tracked trips. Taken literally,
  no bus would ever look live after 6 p.m.
- Alberta stopped changing clocks in 2026 and stays at UTC-6. Older time zone
  data disagrees every winter, so the offset is fixed in `internal/calgary`.
- The feed reports `gtfs_realtime_version: "0.1"` in its header; the payload
  parses fine with standard GTFS-RT v2 bindings.

## Possible next steps

- A daily "leave at" message for a saved trip.
- Record how late each route runs, to show its track record.
- Web push notifications alongside email.
