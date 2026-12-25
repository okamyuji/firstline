package web

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/okamyuji/firstline/internal/app"
	"github.com/okamyuji/firstline/internal/auth"
	"github.com/okamyuji/firstline/internal/domain"
	"github.com/okamyuji/firstline/internal/i18n"
)

const (
	maxEmailBytes = 254
	maxTokenBytes = 512

	purchaseCookie = "__Secure-firstline_purchase"
)

// bun rejects a column the struct lacks, so this covers every column of
// get_event and list_public_events.
type eventRow struct {
	ID               string `bun:"id"`
	OrganizerID      string `bun:"organizer_id"`
	TitleJA          string `bun:"title_ja"`
	TitleEN          string `bun:"title_en"`
	StartsAt         int64  `bun:"starts_at"`
	EndsAt           int64  `bun:"ends_at"`
	Capacity         int    `bun:"capacity"`
	Price            int    `bun:"price"`
	SaleStartsAt     int64  `bun:"sale_starts_at"`
	NextTicketNumber int    `bun:"next_ticket_number"`
	Remaining        int    `bun:"remaining"`
}

type salesRow struct {
	EventID   string `bun:"event_id"`
	Held      int    `bun:"held"`
	Sold      int    `bun:"sold"`
	Remaining int    `bun:"remaining"`
	Refunds   int    `bun:"refunds"`
}

type purchaseRow struct {
	ID               string         `bun:"id"`
	EventID          string         `bun:"event_id"`
	Email            string         `bun:"email"`
	Lang             string         `bun:"lang"`
	Quantity         int            `bun:"quantity"`
	Amount           int            `bun:"amount"`
	State            string         `bun:"state"`
	ExpiresAt        int64          `bun:"expires_at"`
	PaymentID        sql.NullString `bun:"payment_id"`
	CheckoutURL      sql.NullString `bun:"checkout_url"`
	TicketNumberFrom sql.NullInt64  `bun:"ticket_number_from"`
	UpdatedAt        int64          `bun:"updated_at"`
}

type eventView struct {
	ID, Title, Date, Price, SaleStart string
	Remaining, Capacity               int
	// Open matches the sale window app.Hold enforces; SoldOut is checked only inside it.
	Open, SoldOut bool
}

type purchaseView struct {
	ID, State, Tickets, Deadline, CheckoutURL, PollURL string
	Quantity                                           int
	Held                                               bool
}

var stateKeys = map[domain.State]string{
	domain.StateHeld:      i18n.StatusHeld,
	domain.StatePurchased: i18n.StatusPurchased,
	domain.StateReleased:  i18n.StatusFailed,
	domain.StateExpired:   i18n.StatusExpired,
	domain.StateRefunding: i18n.StatusRefunding,
	domain.StateRefunded:  i18n.StatusRefunded,
}

func (v view) event(e eventRow, now time.Time) eventView {
	title := e.TitleJA
	if v.Lang == "en" {
		title = e.TitleEN
	}
	at := now.UnixMilli()
	return eventView{
		ID: e.ID, Title: title, Date: app.JSTTime(v.Lang, e.StartsAt),
		Price: v.T(i18n.PriceYen, app.Thousands(e.Price)), Remaining: e.Remaining, Capacity: e.Capacity, SaleStart: app.JSTTime(v.Lang, e.SaleStartsAt),
		Open: at >= e.SaleStartsAt && at < e.StartsAt, SoldOut: e.Remaining <= 0,
	}
}

func (v view) purchase(p purchaseRow) purchaseView {
	pv := purchaseView{
		ID: p.ID, State: v.T(stateKeys[domain.State(p.State)]), Quantity: p.Quantity,
		Held: p.State == string(domain.StateHeld), PollURL: statusURL(p.ID),
		Deadline: app.JSTTime(v.Lang, p.ExpiresAt), CheckoutURL: p.CheckoutURL.String,
	}
	if p.TicketNumberFrom.Valid {
		pv.Tickets = app.TicketRange(p.TicketNumberFrom.Int64, p.Quantity)
	}
	return pv
}

func statusURL(id string) string { return "/purchases/" + url.PathEscape(id) }

// showStatus lets the browser open the purchase with a cookie that only this
// purchase's page receives, so the URL alone never opens it.
func (s *server) showStatus(w http.ResponseWriter, r *http.Request, id string, endsAt int64) {
	exp := app.TokenExpiry(endsAt)
	http.SetCookie(w, &http.Cookie{
		Name: purchaseCookie, Value: s.Tokens.Cookie().Issue(id, exp), Path: statusURL(id), Expires: exp,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, statusURL(id), http.StatusSeeOther)
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ErrNotFound
	}
	return err
}

func (s *server) list(w http.ResponseWriter, r *http.Request) {
	v := s.view(r)
	now := s.Clock()
	var rows []eventRow
	if err := s.Store.Select(r.Context(), s.Store.Read, &rows, "list_public_events", now.UnixMilli()); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, e := range rows {
		v.Events = append(v.Events, v.event(e, now))
	}
	v.Title = v.T(i18n.ListHeading)
	s.render(w, r, http.StatusOK, "list", "layout", v)
}

func (s *server) loadEvent(ctx context.Context, id string) (eventRow, error) {
	var e eventRow
	if err := s.Store.Select(ctx, s.Store.Read, &e, "get_event", id); err != nil {
		return e, notFound(err)
	}
	var sales salesRow
	if err := s.Store.Select(ctx, s.Store.Read, &sales, "get_sales", id); err != nil {
		return e, notFound(err)
	}
	e.Remaining = sales.Remaining
	return e, nil
}

func (s *server) detail(w http.ResponseWriter, r *http.Request) {
	s.showDetail(w, r, http.StatusOK, "")
}

func (s *server) showDetail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	e, err := s.loadEvent(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(r)
	v.Event = v.event(e, s.Clock())
	v.Title, v.Error = v.Event.Title, msg
	s.render(w, r, status, "detail", "layout", v)
}

// The response carries the cookie that opens the purchase.
func (s *server) purchase(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.holds.allow(clientIP(r), s.Clock()) {
		s.showDetail(w, r, http.StatusTooManyRequests, s.view(r).T(i18n.ErrTooManyHolds))
		return
	}
	id, endsAt, err := s.hold(r, w)
	if err != nil {
		code, msg := s.errorText(r, s.view(r), err)
		s.showDetail(w, r, code, msg)
		return
	}
	s.showStatus(w, r, id, endsAt)
}

// hold returns the ID of the new purchase and when its event ends.
func (s *server) hold(r *http.Request, w http.ResponseWriter) (string, int64, error) {
	if err := parseForm(w, r); err != nil {
		return "", 0, err
	}
	email := strings.TrimSpace(r.PostForm.Get("email"))
	if !validEmail(email) {
		return "", 0, domain.ErrBadInput
	}
	qty, err := strconv.Atoi(r.PostForm.Get("quantity"))
	if err != nil {
		return "", 0, domain.ErrBadQuantity
	}
	// Loaded first: the token expiry needs ends_at, and a failure after Hold would hide a held purchase.
	e, err := s.loadEvent(r.Context(), r.PathValue("id"))
	if err != nil {
		return "", 0, err
	}
	res, err := s.App.Hold(r.Context(), app.HoldInput{EventID: e.ID, Email: email, Lang: lang(r), Quantity: qty})
	if err != nil {
		return "", 0, err
	}
	return res.PurchaseID, e.EndsAt, nil
}

// validEmail requires a bare address: Address == input rejects display names.
func validEmail(email string) bool {
	if len(email) > maxEmailBytes {
		return false
	}
	a, err := mail.ParseAddress(email)
	return err == nil && a.Address == email
}

// byToken loads the purchase a token signed by tokens names. Every way the token can be
// wrong is ErrNotFound, so the caller cannot tell them apart.
func (s *server) byToken(ctx context.Context, tokens auth.Tokens, token string) (purchaseRow, error) {
	var p purchaseRow
	id, err := tokens.Verify(token, s.Clock())
	if err != nil {
		return p, domain.ErrNotFound
	}
	err = s.Store.Select(ctx, s.Store.Read, &p, "get_purchase", id)
	return p, notFound(err)
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var token string
	if c, err := r.Cookie(purchaseCookie); err == nil {
		token = c.Value
	}
	p, err := s.byToken(r.Context(), s.Tokens.Cookie(), token)
	if errors.Is(err, domain.ErrNotFound) || err == nil && p.ID != r.PathValue("id") {
		toLookup(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v := s.view(r)
	v.Purchase = v.purchase(p)
	v.Title = v.T(i18n.StatusHeading)
	if r.Header.Get("HX-Request") != "true" {
		s.render(w, r, http.StatusOK, "purchase", "layout", v)
		return
	}
	code := http.StatusOK
	if !v.Purchase.Held {
		code = statusStopPolling
	}
	s.render(w, r, code, "purchase", "status", v)
}

// toLookup answers htmx with HX-Redirect: htmx follows a 303 itself and would
// swap the lookup page into the status section.
func toLookup(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("HX-Redirect", "/lookup")
		return
	}
	http.Redirect(w, r, "/lookup", http.StatusSeeOther)
}

// lookupForm fills in the token of a mailed link; the buyer adds the email.
func (s *server) lookupForm(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if len(token) > maxTokenBytes || !cleanText(token) {
		token = ""
	}
	s.showLookup(w, r, http.StatusOK, "", token)
}

func (s *server) showLookup(w http.ResponseWriter, r *http.Request, status int, key, token string) {
	w.Header().Set("Cache-Control", "no-store")
	v := s.view(r)
	v.Title, v.Token = v.T(i18n.LookupHeading), token
	if key != "" {
		v.Error = v.T(key)
	}
	s.render(w, r, status, "lookup", "layout", v)
}

// lookup answers a wrong email and a wrong token with the same page until the
// limit of the purchase is reached, so the form does not tell which one was right.
func (s *server) lookup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := parseForm(w, r); err != nil {
		s.showLookup(w, r, http.StatusBadRequest, i18n.ErrBadInput, "")
		return
	}
	email := strings.TrimSpace(r.PostForm.Get("email"))
	token := strings.TrimSpace(r.PostForm.Get("token"))
	if len(email) > maxEmailBytes || len(token) > maxTokenBytes {
		s.showLookup(w, r, http.StatusBadRequest, i18n.ErrBadInput, "")
		return
	}
	p, endsAt, err := s.match(r, email, token)
	if errors.Is(err, domain.ErrTooManyAttempts) {
		s.showLookup(w, r, http.StatusTooManyRequests, i18n.ErrTooManyLookups, token)
		return
	}
	if errors.Is(err, domain.ErrNotFound) {
		s.showLookup(w, r, http.StatusOK, i18n.LookupMismatch, token)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.showStatus(w, r, p.ID, endsAt)
}

// match returns the purchase the token names when it belongs to email, and when
// its event ends. The throttle keeps whoever holds only the URL from guessing the email.
func (s *server) match(r *http.Request, email, token string) (purchaseRow, int64, error) {
	// An invalid token names no purchase, so its failure counts against the IP alone.
	id, _ := s.Tokens.Verify(token, s.Clock())
	attempt, admitted := s.App.Lookups.Begin(id, clientIP(r), s.Clock())
	if !admitted {
		return purchaseRow{}, 0, domain.ErrTooManyAttempts
	}
	p, err := s.byToken(r.Context(), s.Tokens, token)
	if err == nil && p.Email != strings.ToLower(email) {
		err = domain.ErrNotFound
	}
	if errors.Is(err, domain.ErrNotFound) {
		attempt.Fail(s.Clock())
		return p, 0, err
	}
	attempt.Succeed()
	if err != nil {
		return p, 0, err
	}
	e, err := s.loadEvent(r.Context(), p.EventID)
	return p, e.EndsAt, err
}
