# Security

Found a problem? Please report it privately through
[GitHub's "Report a vulnerability"](https://github.com/aldeeian/transit-monitor/security/advisories/new)
rather than in a public issue.

## What there is to protect

| Asset | Where it lives | Who can reach it |
|---|---|---|
| Database password, email API key | Render environment variables | the running service only; never in the repo or the browser |
| Subscriber emails and their routes | Postgres, `subscriptions` table | the service only |
| Riders' saved trips and routes | the rider's own browser | nobody else |
| Alerts, schedule, history | public open data | everyone |

There are no accounts, passwords, payments or admin pages, so there is no login
to break into. Managing the app means signing in to GitHub, Render, Vercel,
Supabase, Resend or UptimeRobot, so those accounts are the real admin layer and
need two-factor sign-in.

## Layers

```
rider's browser
   |  HTTPS only; the page may load its own files and call one API (CSP)
Cloudflare / Vercel edge        absorbs floods, ends TLS
   |
API (Go, one static binary)     no shell or OS packages, runs as a non-root user
   |  request size, time and rate limits; every input checked against a pattern;
   |  SQL always parameterised; HTML always escaped; errors logged, never returned
Postgres (Supabase)             encrypted connection enforced by the app;
                                row-level security on, with no public policies
```

## Rules the code keeps

- **Sign-ups:** double opt-in; limits per email, per address and per day.
  Changing a confirmed subscription needs a signed link sent to its owner.
- **Email links** open a page with a button. Opening a link never changes anything.
- **Data kept small:** unsubscribing deletes the row, unconfirmed addresses are
  deleted after a week, and trip locations are never stored or logged.
- **Dependencies:** pinned, and scanned on every push and every Monday
  (`govulncheck`, `npm audit`, CodeQL).

## Known limits

- The service signs in to Postgres as the project's main role. A role limited to
  the four tables would contain a break-in better.
- The database connection is encrypted, but its certificate isn't checked
  against Supabase's CA.
- The dashboard's policy allows inline scripts, which Next.js needs for static pages.
- Rate limits are held in memory, so a restart resets them.
