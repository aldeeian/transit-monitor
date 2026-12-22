package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/mail"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"transit-monitor/internal/email"
	"transit-monitor/internal/notify"
	"transit-monitor/internal/store"
)

type subscribeRequest struct {
	Email  string   `json:"email"`
	Routes []string `json:"routes"`
}

func (s *Server) handleSubscribe(w http.ResponseWriter, r *http.Request) {
	if s.sender == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "subscriptions not enabled"})
		return
	}
	if origin := r.Header.Get("Origin"); s.dashboard != "" && origin != "" && origin != s.dashboard {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "sign up on the dashboard itself"})
		return
	}
	// The endpoint sends email, so it gets abuse limits: per IP, per email
	// and overall. Generous for humans, hostile to scripts.
	if !s.limiter.allow("ip:"+clientIP(r, s.trustProxy), 20, time.Hour) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many subscribe attempts, try again later"})
		return
	}
	var req subscribeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	addr, err := mail.ParseAddress(strings.TrimSpace(req.Email))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid email address"})
		return
	}
	if !s.limiter.allow("email:"+strings.ToLower(addr.Address), 3, 24*time.Hour) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many confirmation emails for this address today"})
		return
	}
	var routes []string
	for _, rt := range req.Routes {
		rt = strings.TrimSpace(rt)
		if routeRe.MatchString(rt) && !slices.Contains(routes, rt) {
			routes = append(routes, rt)
		}
	}
	if len(routes) == 0 || len(routes) > 20 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "pick between 1 and 20 routes"})
		return
	}

	// Confirmations share the provider's daily quota with real alerts, so a
	// burst of sign-ups must not be able to use it all.
	if !s.limiter.allow("confirmations", 60, 24*time.Hour) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "sign-ups are busy today, try again tomorrow"})
		return
	}

	recipient := strings.ToLower(addr.Address)
	link, err := s.confirmLink(r.Context(), recipient, routes)
	if err != nil {
		serverError(w, "prepare subscription", err)
		return
	}
	subject, body := notify.ConfirmationEmail(link, routes)
	if err := s.sender.Send(r.Context(), recipient, subject, body); err != nil {
		// Resend sandbox (no verified domain yet) 403s any recipient other
		// than the account owner — surface that honestly instead of a 500.
		var apiErr *email.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
			log.Printf("subscribe: sandbox restriction, a verified domain is needed")
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"error": "email alerts are in a limited beta and not open to new addresses yet — check back soon",
			})
			return
		}
		serverError(w, "send confirmation", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "confirmation_sent",
		"detail": "Check your email and confirm. Alerts start after that.",
	})
}

// confirmLink returns the URL that activates routes for email.
//
// A new or unconfirmed address gets a row with a fresh token. A confirmed one
// is left untouched until its owner confirms: the requested routes travel in
// the link, signed with the subscription's own secret token. Otherwise anyone
// who knows an address could switch off its alerts by "subscribing" it again.
func (s *Server) confirmLink(ctx context.Context, email string, routes []string) (string, error) {
	current, err := s.store.VerifiedSubscription(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		sub, err := s.store.UpsertSubscription(ctx, email, routes)
		if err != nil {
			return "", err
		}
		return s.publicURL + "/api/verify?token=" + url.QueryEscape(sub.Token), nil
	}
	if err != nil {
		return "", err
	}
	id := strconv.FormatInt(current.ID, 10)
	list := strings.Join(routes, ",")
	exp := strconv.FormatInt(time.Now().Add(48*time.Hour).Unix(), 10)
	q := url.Values{"change": {id}, "routes": {list}, "exp": {exp}, "sig": {signChange(current.Token, id, list, exp)}}
	return s.publicURL + "/api/verify?" + q.Encode(), nil
}

func signChange(secret, id, routes, exp string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(id + "|" + routes + "|" + exp))
	return hex.EncodeToString(mac.Sum(nil))
}

// The links in emails open a page with a button, and only the button (a POST)
// changes anything. Mail scanners fetch every link they see, which would
// otherwise confirm or cancel subscriptions without the owner.

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	if r.FormValue("change") != "" {
		s.handleRouteChange(w, r)
		return
	}
	token := r.FormValue("token")
	lookup := s.store.SubscriptionByToken
	if r.Method == http.MethodPost {
		lookup = s.store.VerifySubscription
	}
	sub, err := lookup(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		s.expiredLink(w)
		return
	}
	if err != nil {
		serverError(w, "verify", err)
		return
	}
	routes := strings.Join(sub.Routes, ", ")
	if r.Method != http.MethodPost {
		s.page(w, http.StatusOK, pageData{
			Title:  "Confirm your alerts",
			Text:   "We'll email " + sub.Email + " when Calgary Transit reports a problem on route " + routes + ".",
			Button: "Turn on alerts", Action: "/api/verify", Fields: map[string]string{"token": token},
		})
		return
	}
	s.alertsOn(w, sub.Email, routes)
}

func (s *Server) handleRouteChange(w http.ResponseWriter, r *http.Request) {
	idText, list, exp, sig := r.FormValue("change"), r.FormValue("routes"), r.FormValue("exp"), r.FormValue("sig")
	id, _ := strconv.ParseInt(idText, 10, 64)
	expires, _ := strconv.ParseInt(exp, 10, 64)
	sub, err := s.store.SubscriptionByID(r.Context(), id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		serverError(w, "route change", err)
		return
	}
	if err != nil || time.Now().Unix() > expires ||
		!hmac.Equal([]byte(sig), []byte(signChange(sub.Token, idText, list, exp))) {
		s.expiredLink(w)
		return
	}
	routes := strings.Split(list, ",")
	if r.Method != http.MethodPost {
		s.page(w, http.StatusOK, pageData{
			Title: "Change your routes",
			Text: "Alerts for " + sub.Email + " now cover route " + strings.Join(sub.Routes, ", ") +
				". Change that to route " + strings.Join(routes, ", ") + "?",
			Button: "Change routes", Action: "/api/verify",
			Fields: map[string]string{"change": idText, "routes": list, "exp": exp, "sig": sig},
		})
		return
	}
	if err := s.store.SetRoutes(r.Context(), id, routes); err != nil {
		serverError(w, "set routes", err)
		return
	}
	s.alertsOn(w, sub.Email, strings.Join(routes, ", "))
}

func (s *Server) handleUnsubscribe(w http.ResponseWriter, r *http.Request) {
	token := r.FormValue("token")
	if r.Method != http.MethodPost {
		sub, err := s.store.SubscriptionByToken(r.Context(), token)
		if err == nil {
			s.page(w, http.StatusOK, pageData{
				Title:  "Stop these alerts?",
				Text:   sub.Email + " gets alerts for route " + strings.Join(sub.Routes, ", ") + ".",
				Button: "Unsubscribe", Action: "/api/unsubscribe", Fields: map[string]string{"token": token},
			})
			return
		}
		if !errors.Is(err, store.ErrNotFound) {
			serverError(w, "unsubscribe", err)
			return
		}
	}
	email, err := s.store.Unsubscribe(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		s.page(w, http.StatusNotFound, pageData{Title: "Already unsubscribed",
			Text: "This link was already used, so there's nothing left to turn off."})
		return
	}
	if err != nil {
		serverError(w, "unsubscribe", err)
		return
	}
	s.page(w, http.StatusOK, pageData{Title: "Unsubscribed",
		Text: email + " has been deleted and won't get any more alerts."})
}

func (s *Server) alertsOn(w http.ResponseWriter, email, routes string) {
	s.page(w, http.StatusOK, pageData{Title: "Alerts are on",
		Text: "We'll email " + email + " about route " + routes + ", usually within a minute of Calgary Transit posting a problem."})
}

func (s *Server) expiredLink(w http.ResponseWriter) {
	s.page(w, http.StatusNotFound, pageData{Title: "This link no longer works",
		Text: "It was replaced by a newer one or has expired. Sign up again to get a fresh link."})
}

type pageData struct {
	Title, Text, Button, Action string
	Fields                      map[string]string
	Home                        string
}

var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html><html lang="en"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex">
<title>{{.Title}}</title>
<style>
:root{color-scheme:light dark;--bg:#f4f5f3;--fg:#17191a;--muted:#555c60;--act:#17191a;--on:#fff}
@media(prefers-color-scheme:dark){:root{--bg:#131516;--fg:#eceeed;--muted:#a3aaad;--act:#ffb52e;--on:#17191a}}
body{margin:0;background:var(--bg);color:var(--fg);font:17px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:32rem;margin:0 auto;padding:18vh 20px 40px}
h1{font-size:28px;line-height:1.2;margin:0 0 12px}p{margin:0 0 24px;color:var(--muted);overflow-wrap:anywhere}
button{font:inherit;font-weight:600;min-height:48px;padding:0 20px;border:0;border-radius:6px;background:var(--act);color:var(--on);cursor:pointer}
a{color:inherit}
</style>
<main><h1>{{.Title}}</h1><p>{{.Text}}</p>
{{if .Button}}<form method="post" action="{{.Action}}">{{range $k, $v := .Fields}}<input type="hidden" name="{{$k}}" value="{{$v}}">{{end}}<button>{{.Button}}</button></form>
{{else if .Home}}<a href="{{.Home}}">See what's disrupted now</a>{{end}}</main></html>`))

// page renders the small pages behind email links.
func (s *Server) page(w http.ResponseWriter, code int, d pageData) {
	d.Home = s.dashboard
	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, d); err != nil {
		serverError(w, "render page", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	w.Write(buf.Bytes())
}
