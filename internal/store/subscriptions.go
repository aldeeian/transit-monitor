package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

var ErrNotFound = errors.New("not found")

// Subscription as stored; Token drives both verify and unsubscribe links.
type Subscription struct {
	ID         int64
	Email      string
	Routes     []string
	Token      string
	VerifiedAt *time.Time
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// UpsertSubscription creates or replaces the subscription for an email.
// Any change (including route edits) resets verification and issues a new
// token, so every active subscription has clicked a confirm link for its
// current route set (double opt-in).
func (s *Store) UpsertSubscription(ctx context.Context, email string, routes []string) (Subscription, error) {
	token, err := newToken()
	if err != nil {
		return Subscription{}, err
	}
	if routes == nil {
		routes = []string{}
	}
	var sub Subscription
	err = s.pool.QueryRow(ctx, `
		INSERT INTO subscriptions (email, routes, token)
		VALUES ($1, $2, $3)
		ON CONFLICT (email) DO UPDATE SET
			routes = EXCLUDED.routes,
			token = EXCLUDED.token,
			verified_at = NULL,
			created_at = now()
		RETURNING id, email, routes, token, verified_at`,
		email, routes, token).
		Scan(&sub.ID, &sub.Email, &sub.Routes, &sub.Token, &sub.VerifiedAt)
	return sub, err
}

// SubscriptionByToken looks a subscription up without changing it.
func (s *Store) SubscriptionByToken(ctx context.Context, token string) (Subscription, error) {
	return s.oneSubscription(ctx, `token = $1`, token)
}

// SubscriptionByID looks a subscription up without changing it.
func (s *Store) SubscriptionByID(ctx context.Context, id int64) (Subscription, error) {
	return s.oneSubscription(ctx, `id = $1`, id)
}

// VerifiedSubscription returns the confirmed subscription for an email, or
// ErrNotFound when there is none or it was never confirmed.
func (s *Store) VerifiedSubscription(ctx context.Context, email string) (Subscription, error) {
	return s.oneSubscription(ctx, `email = $1 AND verified_at IS NOT NULL`, email)
}

func (s *Store) oneSubscription(ctx context.Context, where string, arg any) (Subscription, error) {
	var sub Subscription
	err := s.pool.QueryRow(ctx,
		`SELECT id, email, routes, token, verified_at FROM subscriptions WHERE `+where, arg).
		Scan(&sub.ID, &sub.Email, &sub.Routes, &sub.Token, &sub.VerifiedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	return sub, err
}

// SetRoutes changes the routes of a confirmed subscription. The token stays
// the same so unsubscribe links in earlier emails keep working.
func (s *Store) SetRoutes(ctx context.Context, id int64, routes []string) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE subscriptions SET routes = $2 WHERE id = $1 AND verified_at IS NOT NULL`, id, routes)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// DeleteUnconfirmed forgets addresses that were never confirmed. Whoever owns
// them didn't ask to be stored.
func (s *Store) DeleteUnconfirmed(ctx context.Context, olderThan time.Duration) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM subscriptions WHERE verified_at IS NULL AND created_at < $1`, time.Now().Add(-olderThan))
	return tag.RowsAffected(), err
}

// VerifySubscription activates the subscription for a token. Returns the
// subscription; ErrNotFound for an unknown token. Verifying twice is a
// no-op (stays verified, original timestamp kept).
func (s *Store) VerifySubscription(ctx context.Context, token string) (Subscription, error) {
	var sub Subscription
	err := s.pool.QueryRow(ctx, `
		UPDATE subscriptions
		SET verified_at = COALESCE(verified_at, now())
		WHERE token = $1
		RETURNING id, email, routes, token, verified_at`,
		token).
		Scan(&sub.ID, &sub.Email, &sub.Routes, &sub.Token, &sub.VerifiedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	return sub, err
}

// Unsubscribe deletes the subscription for a token (one-click, no login).
func (s *Store) Unsubscribe(ctx context.Context, token string) (string, error) {
	var email string
	err := s.pool.QueryRow(ctx,
		`DELETE FROM subscriptions WHERE token = $1 RETURNING email`, token).
		Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return email, err
}

// PendingNotification is one email that should be sent: a new-disruption
// event matched to a verified subscription that hasn't been notified yet.
type PendingNotification struct {
	EventID        int64
	SubscriptionID int64
	Email          string
	Token          string
	AlertID        string
	Header         string
	Effect         string
	Description    string
	AlertRoutes    []string
	SubRoutes      []string
	StartsAt       *time.Time
	EndsAt         *time.Time
}

// PendingNotifications matches unclaimed 'new' events against verified
// subscriptions by route overlap. Events that predate a subscription's
// verification are excluded, so a fresh subscriber isn't flooded with the
// existing backlog, and so are alerts that ended before the email went out.
func (s *Store) PendingNotifications(ctx context.Context, limit int) ([]PendingNotification, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.id, s.id, s.email, s.token,
		       a.id, a.header, a.effect, a.description, a.routes, s.routes,
		       a.starts_at, a.ends_at
		FROM alert_events e
		JOIN alerts a ON a.id = e.alert_id
		JOIN subscriptions s ON s.verified_at IS NOT NULL
		                    AND a.routes && s.routes
		WHERE e.kind = 'new'
		  AND a.resolved_at IS NULL
		  AND e.occurred_at >= s.verified_at
		  AND NOT EXISTS (
		      SELECT 1 FROM notifications_sent ns
		      WHERE ns.subscription_id = s.id AND ns.event_id = e.id)
		ORDER BY e.id
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []PendingNotification{}
	for rows.Next() {
		var p PendingNotification
		if err := rows.Scan(&p.EventID, &p.SubscriptionID, &p.Email, &p.Token,
			&p.AlertID, &p.Header, &p.Effect, &p.Description,
			&p.AlertRoutes, &p.SubRoutes, &p.StartsAt, &p.EndsAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EmailsSentSince counts alert emails sent since t. One email can cover
// several alerts; its claims share a transaction and so a sent_at value.
func (s *Store) EmailsSentSince(ctx context.Context, t time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT DISTINCT subscription_id, sent_at FROM notifications_sent WHERE sent_at >= $1
		) d`, t).Scan(&n)
	return n, err
}

// ClaimAndSend claims (subscription, event) pairs and calls send once for the
// events it won, inside one transaction: if send fails the claims roll back
// and are retried on a later pass; pairs already claimed (restart raced us)
// are left out. Returns whether an email went out.
func (s *Store) ClaimAndSend(ctx context.Context, subscriptionID int64, eventIDs []int64, send func(claimed []int64) error) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		INSERT INTO notifications_sent (subscription_id, event_id)
		SELECT $1, unnest($2::bigint[]) ON CONFLICT DO NOTHING
		RETURNING event_id`, subscriptionID, eventIDs)
	if err != nil {
		return false, err
	}
	claimed, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return false, err
	}
	if len(claimed) == 0 {
		return false, nil // already sent
	}
	if err := send(claimed); err != nil {
		return false, err // rollback claims; retried next pass
	}
	if err := tx.Commit(ctx); err != nil {
		// The email is already out but the claim is lost, so the retry will
		// resend it: report it as sent-with-error rather than silently
		// looking like a plain failure.
		return true, fmt.Errorf("commit claim after send (recipient may get a duplicate on retry): %w", err)
	}
	return true, nil
}
