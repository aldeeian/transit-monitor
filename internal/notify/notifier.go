// Package notify turns new alert_events rows into subscriber emails. It runs
// after each successful poll (no second poller): the caller invokes Run, which
// claims and sends anything pending. Claim + send share a transaction, so
// restarts can't duplicate.
package notify

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	_ "time/tzdata" // the production image may not ship a zone database

	"transit-monitor/internal/email"
	"transit-monitor/internal/store"
)

type Notifier struct {
	Store     *store.Store
	Sender    email.Sender
	PublicURL string // base URL of the API, for verify/unsubscribe links
	Dashboard string // base URL of the dashboard, for "view status" links
	// DailyLimit caps alert emails per UTC day (0 = no cap). Providers with a
	// daily quota reject everything past it, including confirmation emails.
	DailyLimit int

	failures map[int64]failure // by subscription ID; Run is not concurrent
}

type failure struct {
	count int
	retry time.Time
}

// Run sends each subscriber at most one email covering everything pending for
// them, most serious first, and reports how many went out. A failure on one
// recipient doesn't block the batch: it stays unclaimed for a later pass and
// is joined into the returned error so the caller decides how to surface it.
func (n *Notifier) Run(ctx context.Context) (sent int, err error) {
	pending, err := n.Store.PendingNotifications(ctx, 2000)
	if err != nil {
		return 0, fmt.Errorf("list pending: %w", err)
	}
	if len(pending) == 0 {
		return 0, nil
	}
	budget := -1
	if n.DailyLimit > 0 {
		used, err := n.Store.EmailsSentSince(ctx, time.Now().UTC().Truncate(24*time.Hour))
		if err != nil {
			return 0, fmt.Errorf("count sent today: %w", err)
		}
		budget = max(0, n.DailyLimit-used)
	}

	var errs []error
	groups := groupBySubscriber(pending)
	for i, group := range groups {
		if sent == budget {
			errs = append(errs, fmt.Errorf("daily email limit of %d reached, %d subscriber(s) waiting", n.DailyLimit, len(groups)-i))
			break
		}
		first := group[0]
		if time.Now().Before(n.failures[first.SubscriptionID].retry) {
			continue
		}
		ids := make([]int64, len(group))
		for i, p := range group {
			ids[i] = p.EventID
		}
		ok, err := n.Store.ClaimAndSend(ctx, first.SubscriptionID, ids, func(claimed []int64) error {
			won := slices.DeleteFunc(slices.Clone(group), func(p store.PendingNotification) bool {
				return !slices.Contains(claimed, p.EventID)
			})
			subject, body := n.alertEmail(won)
			return n.Sender.Send(ctx, first.Email, subject, body)
		})
		if ok {
			sent++
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("send to subscription %d: %w", first.SubscriptionID, err))
			n.recordFailure(first.SubscriptionID)
			var apiErr *email.APIError
			if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests {
				break // the provider is refusing everyone; try again next pass
			}
			continue
		}
		delete(n.failures, first.SubscriptionID)
	}
	return sent, errors.Join(errs...)
}

// recordFailure retries on the next pass after a first failure, then backs off
// up to an hour, so one dead address isn't tried every 30 seconds forever.
func (n *Notifier) recordFailure(subID int64) {
	if n.failures == nil {
		n.failures = map[int64]failure{}
	}
	f := n.failures[subID]
	f.count++
	if f.count > 1 {
		f.retry = time.Now().Add(min(time.Hour, time.Minute<<min(f.count-2, 6)))
	}
	n.failures[subID] = f
}

// groupBySubscriber collects each subscriber's alerts, worst first, and orders
// subscribers by their worst alert so a tight daily limit goes to the riders
// with no service before the ones with a moved stop.
func groupBySubscriber(pending []store.PendingNotification) [][]store.PendingNotification {
	index := map[int64]int{}
	var groups [][]store.PendingNotification
	for _, p := range pending {
		i, ok := index[p.SubscriptionID]
		if !ok {
			i = len(groups)
			index[p.SubscriptionID] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], p)
	}
	for _, g := range groups {
		slices.SortStableFunc(g, func(a, b store.PendingNotification) int { return rank(a.Effect) - rank(b.Effect) })
	}
	slices.SortStableFunc(groups, func(a, b []store.PendingNotification) int { return rank(a[0].Effect) - rank(b[0].Effect) })
	return groups
}

func rank(effect string) int {
	switch effect {
	case "no service":
		return 0
	case "significant delays", "reduced service":
		return 1
	case "detour", "stop moved", "modified service", "accessibility issue":
		return 2
	}
	return 3
}

// matchedRoutes intersects the alert's routes with the subscriber's.
func matchedRoutes(alertRoutes, subRoutes []string) []string {
	var out []string
	for _, r := range alertRoutes {
		if slices.Contains(subRoutes, r) {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		// The DB matched on route overlap, so this shouldn't happen; fall
		// back to the alert's routes rather than sending a blank line.
		return alertRoutes
	}
	return out
}

var calgary = func() *time.Location {
	loc, err := time.LoadLocation("America/Edmonton")
	if err != nil {
		return time.UTC
	}
	return loc
}()

// when describes an alert's active period in Calgary time.
func when(start, end *time.Time, now time.Time) string {
	const layout = "Mon Jan 2, 3:04 PM"
	var parts []string
	if start != nil && start.After(now) {
		parts = append(parts, "Starts "+start.In(calgary).Format(layout))
	}
	// The agency uses far-future end dates to mean "until further notice".
	if end != nil && end.Before(now.AddDate(1, 0, 0)) {
		parts = append(parts, "Until "+end.In(calgary).Format(layout))
	}
	return strings.Join(parts, " · ")
}

func (n *Notifier) alertEmail(alerts []store.PendingNotification) (subject, body string) {
	first := alerts[0]
	routes := strings.Join(matchedRoutes(first.AlertRoutes, first.SubRoutes), ", ")
	subject = fmt.Sprintf("Route %s: %s", routes, first.Effect)
	if extra := len(alerts) - 1; extra > 0 {
		subject += fmt.Sprintf(" (+%d more)", extra)
	}

	var b strings.Builder
	b.WriteString(`<div style="font-family:system-ui,-apple-system,Segoe UI,sans-serif;font-size:16px;line-height:1.5;color:#1b1d1f;max-width:560px">`)
	for i, p := range alerts {
		matched := matchedRoutes(p.AlertRoutes, p.SubRoutes)
		if i > 0 {
			b.WriteString(`<hr style="border:0;border-top:1px solid #d5d8db;margin:24px 0">`)
		}
		fmt.Fprintf(&b, `<p style="margin:0 0 4px"><strong>Route %s: %s</strong></p>`,
			html.EscapeString(strings.Join(matched, ", ")), html.EscapeString(p.Effect))
		if p.Header != "" {
			fmt.Fprintf(&b, `<p style="margin:0 0 4px">%s</p>`, html.EscapeString(p.Header))
		}
		if w := when(p.StartsAt, p.EndsAt, time.Now()); w != "" {
			fmt.Fprintf(&b, `<p style="margin:0 0 8px;color:#5b6168">%s</p>`, w)
		}
		if p.Description != "" && p.Description != p.Header {
			fmt.Fprintf(&b, `<div style="white-space:pre-wrap;color:#3c4146;font-size:15px">%s</div>`,
				html.EscapeString(p.Description))
		}
		if n.Dashboard != "" && len(matched) > 0 {
			fmt.Fprintf(&b, `<p><a href="%s/route/%s">See route %s now</a></p>`,
				n.Dashboard, url.PathEscape(matched[0]), html.EscapeString(matched[0]))
		}
	}
	fmt.Fprintf(&b, `<hr style="border:0;border-top:1px solid #d5d8db;margin:24px 0"><p style="color:#5b6168;font-size:13px">`+
		`You asked for alerts on route %s. This is an independent project, not Calgary Transit. `+
		`<a href="%s/api/unsubscribe?token=%s">Unsubscribe</a></p></div>`,
		html.EscapeString(strings.Join(first.SubRoutes, ", ")), n.PublicURL, url.QueryEscape(first.Token))
	return subject, b.String()
}

// ConfirmationEmail builds the double-opt-in email sent on subscribe.
func ConfirmationEmail(link string, routes []string) (subject, body string) {
	r := strings.Join(routes, ", ")
	subject = "Confirm your alerts for route " + r
	body = fmt.Sprintf(`<div style="font-family:system-ui,-apple-system,Segoe UI,sans-serif;font-size:16px;line-height:1.5;color:#1b1d1f;max-width:560px">`+
		`<p>Get an email when Calgary Transit reports a problem on route <strong>%s</strong>?</p>`+
		`<p><a href="%s">Confirm alerts</a></p>`+
		`<p style="color:#5b6168;font-size:13px">If you didn't ask for this, ignore this email and nothing will change.</p></div>`,
		html.EscapeString(r), html.EscapeString(link))
	return subject, body
}
