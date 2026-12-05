package webhooks

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

// timeout is the spec's "no response within 5 seconds is a failure".
const timeout = 5 * time.Second

var errBlocked = errors.New("webhook host resolves to a private address")

// Guard decides where webhooks may go (T1). A host in the allowlist (WEBHOOK_ALLOWED_HOSTS)
// goes anywhere; any other host must not be a blocked name, and EVERY address it resolves
// to must be public. Delivery dials only an address that was checked, so a DNS answer that
// changes between the check and the connection (rebinding) can't reach inside.
type Guard struct {
	allowed []string
	lookup  func(ctx context.Context, host string) ([]netip.Addr, error)
	dial    func(ctx context.Context, network, addr string) (net.Conn, error)
}

// NewGuard returns a Guard using the system resolver. allowed is lowercased.
func NewGuard(allowed []string) Guard {
	var d net.Dialer
	return Guard{
		allowed: allowed,
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dial: d.DialContext,
	}
}

// resolve returns the addresses host may be reached at, or errBlocked if any is private.
// An IP literal resolves to itself.
func (g Guard) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		if BlockedAddr(a) {
			return nil, errBlocked
		}
		return []netip.Addr{a}, nil
	}
	if BlockedName(host) {
		return nil, errBlocked
	}
	addrs, err := g.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, errors.New("no addresses")
	}
	for _, a := range addrs {
		if BlockedAddr(a) {
			return nil, errBlocked
		}
	}
	return addrs, nil
}

// CheckRegistration refuses a host that is blocked now. A host that doesn't resolve at all
// is accepted: it can't point inside, and delivery checks again before every connection.
func (g Guard) CheckRegistration(ctx context.Context, host string) error {
	if Allowed(host, g.allowed) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := g.resolve(ctx, host); errors.Is(err, errBlocked) {
		return err
	}
	return nil
}

// DialContext is the transport's only way to open a connection: it resolves the host,
// checks every address, then connects to a checked address by IP, never by name.
func (g Guard) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if Allowed(host, g.allowed) {
		return g.dial(ctx, network, addr) // by name, safely: the operator exempted exactly this host
	}
	addrs, err := g.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		var c net.Conn
		if c, err = g.dial(ctx, network, net.JoinHostPort(a.String(), port)); err == nil {
			return c, nil
		}
	}
	return nil, err
}

// HTTPSender posts deliveries through a Guard.
type HTTPSender struct{ client *http.Client }

// NewHTTPSender returns a sender whose every connection goes through g.DialContext. It uses
// no proxy, never follows a redirect (the 3xx is the answer, and a failure), opens a fresh
// connection per delivery (so every delivery resolves and checks again), and gives up after
// 5 seconds.
func NewHTTPSender(g Guard) HTTPSender {
	return HTTPSender{client: &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:               nil, // never HTTP(S)_PROXY: a proxy would connect to the unchecked name
			DialContext:         g.DialContext,
			DisableKeepAlives:   true,
			TLSHandshakeTimeout: timeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Send posts body to rawURL with the signature headers and returns the response status, or
// nil if there was no response (refused, blocked, timed out). Errors are not returned or
// logged: they carry the URL, which may hold the receiver's own credentials.
func (s HTTPSender) Send(ctx context.Context, rawURL string, timestamp int64, signature string, body []byte) *int {
	u, err := ParseURL(rawURL)
	if err != nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Gatehouse-Webhooks/1")
	req.Header.Set("X-Gatehouse-Timestamp", strconv.FormatInt(timestamp, 10))
	req.Header.Set("X-Gatehouse-Signature", signature)
	res, err := s.client.Do(req)
	if err != nil {
		return nil
	}
	res.Body.Close()
	status := res.StatusCode
	return &status
}
