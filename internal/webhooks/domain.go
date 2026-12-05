// Package webhooks is webhook subscriptions and the outbox. Every domain calls Emit inside
// its own transaction; this package owns the routes, the private-address block (T1) and the
// worker that delivers the outbox, signed, with retries.
package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/snowtheghost/gatehouse/internal/platform/apperr"
	"github.com/snowtheghost/gatehouse/internal/platform/clock"
)

// Event types.
const (
	OrderPaid        = "order.paid"
	OrderRefunded    = "order.refunded"
	TicketCheckedIn  = "ticket.checked_in"
	WaitlistPromoted = "waitlist.promoted"
	EventCancelled   = "event.cancelled"
	// TicketTransferred is Addendum B's new type: data is {ticket, from_email, to_email}, no code (D33).
	TicketTransferred = "ticket.transferred"
)

var eventTypes = map[string]bool{OrderPaid: true, OrderRefunded: true, TicketCheckedIn: true, WaitlistPromoted: true, EventCancelled: true,
	TicketTransferred: true}

// Outbox row states.
const (
	statePending   = "pending"
	stateDelivered = "delivered"
	stateFailed    = "failed"
)

// MaxAttempts is the spec's "up to 5 attempts in total".
const MaxAttempts = 5

// maxURLLength bounds a webhook URL.
const maxURLLength = 2048

// Webhook is a subscription. Secret is shown only once, at creation, so it is never in JSON.
type Webhook struct {
	Seq       int64      `json:"-"`
	ID        string     `json:"id"`
	OrgID     string     `json:"org_id"`
	URL       string     `json:"url"`
	Events    []string   `json:"events"`
	Secret    string     `json:"-"`
	CreatedAt clock.Time `json:"created_at"`
	// LeadUserID is the lead who created the webhook, nil when an org owner did (Addendum A).
	LeadUserID *string `json:"-"`
}

// Manager is who manages webhooks on one request (Addendum A, "Leads"; D16): an org owner
// manages every webhook of the org; a lead manages only the webhooks they created.
type Manager struct {
	LeadID string // the lead's user id; "" for an org owner
}

// Lead is the owner of a webhook m creates: nil for an org owner (it receives everything).
func (m Manager) Lead() *string {
	if m.LeadID == "" {
		return nil
	}
	return &m.LeadID
}

// Owns reports whether m may see w, delete it and read its deliveries. Another lead's
// webhook, or an owner's, is 404 to a lead: it is not theirs to know about.
func (m Manager) Owns(w Webhook) bool {
	return m.LeadID == "" || w.LeadUserID != nil && *w.LeadUserID == m.LeadID
}

// Delivery is one attempt to deliver one event to one webhook.
type Delivery struct {
	Seq        int64      `json:"-"`
	ID         string     `json:"id"`
	EventID    string     `json:"event_id"` // the "id" in the delivered body
	Type       string     `json:"type"`
	Attempt    int        `json:"attempt"`
	StatusCode *int       `json:"status_code"` // nil when there was no response
	CreatedAt  clock.Time `json:"created_at"`
}

// Payload is the delivered body: {"id","type","created_at","data"}.
type Payload struct {
	ID        string     `json:"id"`
	Type      string     `json:"type"`
	CreatedAt clock.Time `json:"created_at"`
	Data      any        `json:"data"`
}

// Job is a claimed outbox row with what is needed to send it.
type Job struct {
	RowID     string
	OrgID     string
	WebhookID string
	URL       string
	Secret    string
	Payload   []byte
	Attempts  int // attempts made before this one
}

// ValidateEvents returns the subscribed event types without duplicates, or 400 if the list
// is empty or names a type the spec doesn't define.
func ValidateEvents(events []string) ([]string, error) {
	if len(events) == 0 {
		return nil, apperr.Invalid("events must be a non-empty list")
	}
	out := make([]string, 0, len(events))
	seen := map[string]bool{}
	for _, e := range events {
		if !eventTypes[e] {
			return nil, apperr.Invalid("unknown event type %q", e)
		}
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out, nil
}

// ParseURL checks a webhook URL's form: http or https, a host, no userinfo, a valid port,
// and no shorthand numeric host ("2130706433", "127.1", "0x7f.0.0.1") that a resolver
// might read as an IP address. Where the host points is checked separately (Guard).
func ParseURL(raw string) (*url.URL, error) {
	bad := apperr.Invalid("url must be an absolute http or https URL")
	if raw == "" || len(raw) > maxURLLength {
		return nil, apperr.Invalid("url must be 1 to %d characters", maxURLLength)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.Hostname() == "" {
		return nil, bad
	}
	if u.User != nil {
		return nil, apperr.Invalid("url must not contain a username or password")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return nil, bad
		}
	}
	if _, err := netip.ParseAddr(u.Hostname()); err != nil && numericLooking(u.Hostname()) {
		return nil, apperr.Invalid("url host must be a name or a standard IP address")
	}
	return u, nil
}

// numericLooking reports whether host's last label is all digits or hex with 0x: never a
// real domain name (no top-level domain is numeric), but some resolvers read it as an IPv4.
func numericLooking(host string) bool {
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	last := strings.ToLower(labels[len(labels)-1])
	if strings.HasPrefix(last, "0x") {
		return true
	}
	if last == "" {
		return false
	}
	for _, c := range last {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// blockedNames are refused before any lookup: they name the machine itself or a cloud
// metadata service.
var blockedNames = map[string]bool{"localhost": true, "metadata.google.internal": true}

// BlockedName reports whether host (any case, with or without a trailing dot) is a name
// that always points inside: localhost, *.localhost, or a metadata service.
func BlockedName(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	return blockedNames[h] || strings.HasSuffix(h, ".localhost")
}

// blockedPrefixes are the ranges netip's predicates don't already cover.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, and broadcast
	netip.MustParsePrefix("::/96"),           // IPv4-compatible IPv6
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64: reaches any IPv4, private ones included
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local NAT64
	netip.MustParsePrefix("2002::/16"),       // 6to4: embeds any IPv4
	netip.MustParsePrefix("2001::/32"),       // Teredo: embeds any IPv4
	netip.MustParsePrefix("::ffff:0:0:0/96"), // IPv4-translated (::ffff:0:a.b.c.d)
	netip.MustParsePrefix("fec0::/10"),       // site-local (deprecated, still private in practice)
}

// BlockedAddr reports whether a webhook may never be sent to a: loopback, private (RFC 1918,
// IPv6 ULA fc00::/7, which holds fd00:ec2::254), carrier-grade NAT, link-local (169.254/16,
// which holds 169.254.169.254, and fe80::/10), unspecified, multicast, or another range
// that is not the public internet. IPv4-mapped IPv6 addresses are judged as IPv4.
func BlockedAddr(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Allowed reports whether host is in WEBHOOK_ALLOWED_HOSTS: exact match, ignoring case.
// allowed is already lowercased (config.ParseHosts).
func Allowed(host string, allowed []string) bool {
	h := strings.ToLower(host)
	for _, a := range allowed {
		if h == a {
			return true
		}
	}
	return false
}

// Sign returns the X-Gatehouse-Signature value: "sha256=" + hex HMAC-SHA256 of
// timestamp + "." + body, keyed with the webhook secret.
func Sign(secret string, timestamp int64, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(timestamp, 10)))
	m.Write([]byte("."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// Succeeded reports whether a response status counts as delivered: 2xx only. A redirect,
// any other status, or no response (nil) is a failure.
func Succeeded(status *int) bool { return status != nil && *status >= 200 && *status <= 299 }

// Outcome decides the outbox row's state after attempt (1-based) got status: delivered on
// success; failed after MaxAttempts; otherwise pending again, retried after
// base × 2^(attempt−1).
func Outcome(attempt int, status *int, base time.Duration) (state string, retryIn time.Duration) {
	switch {
	case Succeeded(status):
		return stateDelivered, 0
	case attempt >= MaxAttempts:
		return stateFailed, 0
	default:
		return statePending, base << (attempt - 1)
	}
}

// StripCodes returns data as generic JSON with every "code" field removed at any depth,
// so ticket codes never leave in a webhook (T17).
func StripCodes(data any) (any, error) {
	b, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	return strip(v), nil
}

func strip(v any) any {
	switch x := v.(type) {
	case map[string]any:
		delete(x, "code")
		for k, e := range x {
			x[k] = strip(e)
		}
	case []any:
		for i, e := range x {
			x[i] = strip(e)
		}
	}
	return v
}
