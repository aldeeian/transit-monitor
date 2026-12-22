// Command ingest is the production entrypoint: a single process that polls the
// Calgary Transit GTFS-Realtime feed on a fixed interval and, off that one
// loop, persists normalized disruption events to Postgres, serves the read-only
// JSON API, and emails subscribers when a new disruption hits their route.
//
// With no -db it runs in stdout-only mode (no persistence, no API) for quick
// local inspection; -once polls a single time and exits.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"transit-monitor/internal/api"
	"transit-monitor/internal/email"
	"transit-monitor/internal/gtfsrt"
	"transit-monitor/internal/notify"
	"transit-monitor/internal/planner"
	"transit-monitor/internal/store"
)

func main() {
	alertsURL := flag.String("alerts-url", envOr("ALERTS_URL", gtfsrt.DefaultAlertsURL), "GTFS-RT service alerts feed URL")
	tripsURL := flag.String("trips-url", envOr("TRIPS_URL", gtfsrt.DefaultTripUpdatesURL), "GTFS-RT trip updates feed URL")
	scheduleURL := flag.String("schedule-url", envOr("SCHEDULE_URL", planner.DefaultScheduleURL), "GTFS schedule zip URL")
	interval := flag.Duration("interval", 30*time.Second, "poll interval")
	once := flag.Bool("once", false, "poll a single time and exit")
	dsn := flag.String("db", os.Getenv("DATABASE_URL"), "Postgres DSN (empty = stdout-only, no persistence)")
	listen := flag.String("listen", defaultListen(), "API listen address (empty = no API; requires -db)")
	publicURL := flag.String("public-url", envOr("PUBLIC_URL", "http://127.0.0.1:8080"), "externally reachable API base URL for email links")
	dashURL := flag.String("dashboard-url", envOr("DASHBOARD_URL", "http://127.0.0.1:3000"), "dashboard base URL for email links")
	emailFrom := flag.String("email-from", envOr("EMAIL_FROM", "Transit Monitor <onboarding@resend.dev>"), "From address for outgoing email")
	outbox := flag.String("outbox", ".outbox", "dir for dev-mode emails (used when RESEND_API_KEY is unset)")
	emailLimit := flag.Int("email-daily-limit", envInt("EMAIL_DAILY_LIMIT", 80), "alert emails per UTC day (0 = no limit); keep it under the provider's quota to leave room for confirmations")
	trustProxy := flag.Bool("trust-proxy", envOr("TRUST_PROXY", "") == "true", "read the client IP from proxy headers (only behind a reverse proxy)")
	flag.Parse()

	log.SetFlags(log.Ltime)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fetcher := gtfsrt.NewFetcher(*alertsURL)
	prev := map[string]string(nil) // nil = first poll in stdout-only mode: print full snapshot

	var st *store.Store
	if *dsn != "" {
		var err error
		st, err = store.New(*dsn)
		if err != nil {
			log.Fatalf("FATAL db: %v", err)
		}
		defer st.Close()
	}

	// Email: real Resend sender when a key is present, otherwise .html
	// files in the outbox dir — same pipeline either way.
	var sender email.Sender
	if key := os.Getenv("RESEND_API_KEY"); key != "" {
		sender = &email.ResendSender{APIKey: key, From: *emailFrom}
		log.Printf("email: sending via Resend as %q", *emailFrom)
	} else {
		sender = &email.DevSender{Dir: *outbox}
		log.Printf("email: DEV MODE, writing to %s (set RESEND_API_KEY for real sending)", *outbox)
	}

	var notifier *notify.Notifier
	if st != nil {
		notifier = &notify.Notifier{
			Store: st, Sender: sender,
			PublicURL:  strings.TrimRight(*publicURL, "/"),
			Dashboard:  strings.TrimRight(*dashURL, "/"),
			DailyLimit: *emailLimit,
		}
	}

	health := &api.Health{}
	apiErrCh := make(chan error, 1)
	serving := *listen != "" && st != nil && !*once
	if serving {
		// Health goes stale after 3 missed polls.
		srv := api.NewServer(st, health, 3**interval)
		srv.EnableSubscriptions(sender, *publicURL)
		srv.RestrictSubscribeOrigin(*dashURL)
		srv.TrustProxy(*trustProxy)
		plans := &planner.Service{
			ScheduleURL: *scheduleURL,
			Trips:       gtfsrt.NewFetcher(*tripsURL),
			Alerts: func(ctx context.Context) ([]store.Alert, error) {
				return st.ActiveDisruptions(ctx, "")
			},
		}
		go plans.Run(ctx)
		srv.EnablePlanner(plans)
		go func() { apiErrCh <- srv.Run(ctx, *listen) }()
	}

	if st != nil {
		// Quitting here would leave the app down until someone noticed: hosts
		// give up on a program that keeps crashing. Meanwhile the API is
		// already up, reports itself unhealthy, and can still plan trips.
		connect := func() error {
			cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if err := st.Init(cctx); err != nil {
				return err
			}
			var err error
			prev, err = st.ActiveFingerprints(cctx)
			return err
		}
		for wait := 2 * time.Second; ; wait = min(2*wait, time.Minute) {
			err := connect()
			if err == nil {
				break
			}
			if *once {
				log.Fatalf("FATAL db: %v", err)
			}
			log.Printf("ERROR db not ready (retrying in %s): %v", wait, err)
			health.RecordFailure()
			select {
			case <-ctx.Done():
				return
			case err := <-apiErrCh:
				log.Printf("FATAL api server: %v", err)
				st.Close()
				os.Exit(1)
			case <-time.After(wait):
			}
		}
		log.Printf("db connected: %d known active alerts", len(prev))
	}

	var notifying sync.Mutex
	var passes sync.WaitGroup
	var cleaned time.Time // guarded by notifying
	guard := gtfsrt.DropGuard{MaxHolds: 10}

	poll := func() {
		fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()

		msg, err := fetcher.Fetch(fctx)
		if err != nil {
			log.Printf("ERROR poll failed (will retry next tick): %v", err)
			health.RecordFailure()
			return
		}
		events := gtfsrt.NormalizeAlerts(msg)
		ts := gtfsrt.FeedTimestamp(msg)

		if prev == nil {
			log.Printf("initial snapshot: %d active alerts (feed timestamp %s)", len(events), ts.Format(time.Kitchen))
			for _, ev := range events {
				printEvent("ACTIVE", ev)
			}
			prev = gtfsrt.FingerprintMap(events)
			health.RecordSuccess(ts, len(events))
			return
		}

		if guard.Hold(len(prev), len(events)) {
			log.Printf("WARN feed dropped from %d to %d alerts at once, waiting for it to settle", len(prev), len(events))
			health.RecordSuccess(ts, len(prev))
			return
		}

		d := gtfsrt.Diff(prev, events)
		if len(d.New)+len(d.Changed)+len(d.Resolved) == 0 {
			log.Printf("no changes: %d active alerts (feed timestamp %s)", len(events), ts.Format(time.Kitchen))
		}
		for _, ev := range d.New {
			printEvent("NEW", ev)
		}
		for _, ev := range d.Changed {
			printEvent("UPDATED", ev)
		}
		for _, id := range d.Resolved {
			log.Printf("[RESOLVED] alert %s no longer in feed", id)
		}

		if st != nil {
			// Only advance prev after a successful commit, so a failed
			// write is retried (same diff) on the next tick instead of
			// silently dropping events.
			if err := st.ApplyPoll(fctx, d, events); err != nil {
				log.Printf("ERROR db write failed (will retry next tick): %v", err)
				health.RecordFailure()
				return
			}
		}
		prev = gtfsrt.FingerprintMap(events)
		health.RecordSuccess(ts, len(events))

		// Notify on the poll cadence, but off the poll loop: a hundred slow
		// sends must not delay the next poll. A pass still running when the
		// next poll lands simply carries on; it picks up new events next time.
		if notifier != nil && notifying.TryLock() {
			passes.Add(1)
			go func() {
				defer passes.Done()
				defer notifying.Unlock()
				if time.Since(cleaned) > 24*time.Hour {
					if n, err := st.DeleteUnconfirmed(ctx, 7*24*time.Hour); err != nil {
						log.Printf("ERROR delete unconfirmed sign-ups (will retry): %v", err)
					} else {
						cleaned = time.Now()
						log.Printf("deleted %d unconfirmed sign-up(s)", n)
					}
				}
				nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
				defer cancel()
				context.AfterFunc(ctx, func() { time.AfterFunc(8*time.Second, cancel) })
				n, err := notifier.Run(nctx)
				if n > 0 {
					log.Printf("notify: sent %d email(s)", n)
				}
				if err != nil {
					log.Printf("ERROR notify (will retry): %v", err)
				}
			}()
		}
	}
	defer passes.Wait() // finish or time out before the store closes

	poll()
	if *once {
		return
	}

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	log.Printf("polling every %s (ctrl-c to stop)", *interval)
	for {
		select {
		case <-ctx.Done():
			log.Printf("shutting down")
			if serving {
				<-apiErrCh // let open requests finish
			}
			return
		case err := <-apiErrCh:
			// A dead API (port taken, listener closed) must not leave the
			// process running and looking healthy to the platform.
			if err != nil {
				log.Printf("FATAL api server: %v", err)
				st.Close()
				os.Exit(1)
			}
			log.Printf("api server stopped")
			return
		case <-ticker.C:
			poll()
		}
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	if n, err := strconv.Atoi(os.Getenv(key)); err == nil {
		return n
	}
	return fallback
}

// defaultListen resolves the API bind address: LISTEN_ADDR wins, then a
// platform-provided PORT (Railway/Render style, bind all interfaces), then
// localhost for development.
func defaultListen() string {
	if v := os.Getenv("LISTEN_ADDR"); v != "" {
		return v
	}
	if p := os.Getenv("PORT"); p != "" {
		return "0.0.0.0:" + p
	}
	return "127.0.0.1:8080"
}

func printEvent(tag string, ev gtfsrt.Event) {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s | %s", tag, ev.ID, ev.Effect)
	if ev.Cause != "" && ev.Cause != "unknown cause" {
		fmt.Fprintf(&b, " (%s)", ev.Cause)
	}
	if len(ev.Routes) > 0 {
		fmt.Fprintf(&b, " | routes: %s", strings.Join(ev.Routes, ", "))
	}
	if len(ev.Stops) > 0 {
		fmt.Fprintf(&b, " | %d stop(s)", len(ev.Stops))
	}
	if ev.Header != "" {
		fmt.Fprintf(&b, "\n          %s", ev.Header)
	}
	if ev.Starts != nil {
		fmt.Fprintf(&b, "\n          from %s", ev.Starts.Format("Jan 2 15:04"))
		if ev.Ends != nil {
			fmt.Fprintf(&b, " until %s", ev.Ends.Format("Jan 2 15:04"))
		}
	}
	log.Print(b.String())
}
