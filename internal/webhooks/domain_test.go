package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"reflect"
	"testing"
	"time"
)

func TestValidateEvents(t *testing.T) {
	got, err := ValidateEvents([]string{OrderPaid, OrderRefunded, TicketCheckedIn, WaitlistPromoted, EventCancelled, OrderPaid})
	if err != nil || !reflect.DeepEqual(got, []string{OrderPaid, OrderRefunded, TicketCheckedIn, WaitlistPromoted, EventCancelled}) {
		t.Fatalf("got %v %v", got, err)
	}
	for _, bad := range [][]string{nil, {}, {"order.nope"}, {OrderPaid, ""}, {"ORDER.PAID"}} {
		if _, err := ValidateEvents(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseURL(t *testing.T) {
	for _, ok := range []string{"https://example.com/hook", "http://example.com", "http://example.com:8080/a?b=c",
		"http://8.8.8.8/h", "http://[2001:4860:4860::8888]/h", "https://a.b.c.example.org/x", "http://receiver:8080/x"} {
		if _, err := ParseURL(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	long := "https://example.com/" + string(make([]byte, 2048))
	for _, bad := range []string{"", "ftp://example.com/h", "file:///etc/passwd", "not a url", "example.com/h",
		"http:///nohost", "http://", "javascript:alert(1)", "http:example.com", "https://user:pw@example.com/h",
		"https://user@example.com/h", "http://example.com:0/", "http://example.com:99999/", "http://exa mple.com/",
		"http://2130706433/h", "http://0x7f.0.0.1/h", "http://127.1/h", "http://0177.0.0.1/h", "http://1.2.3/h", long} {
		if _, err := ParseURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestBlockedAddr(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "127.255.0.1", "10.0.0.5", "172.16.0.1", "172.31.255.255", "192.168.1.10",
		"100.64.0.1", "100.127.255.254", "169.254.169.254", "169.254.0.1", "0.0.0.0", "0.1.2.3", "224.0.0.1",
		"239.255.255.250", "255.255.255.255", "240.0.0.1", "198.18.0.1", "192.0.0.170",
		"::1", "::", "fd00::1", "fc00::1", "fd00:ec2::254", "fe80::1", "ff02::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1",
		"::ffff:169.254.169.254", "::7f00:1", "64:ff9b::a00:1", "2002:a00:1::1",
		"fec0::1", "feff:ffff::1", "::ffff:0:7f00:1", "::ffff:0:a00:1", "2001::1", "2001:0:ffff::1"} {
		if !BlockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s not blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "100.128.0.1", "172.32.0.1", "2001:4860:4860::8888",
		"2001:1::1", "2001:db7::1"} {
		if BlockedAddr(netip.MustParseAddr(s)) {
			t.Errorf("%s blocked", s)
		}
	}
}

func TestBlockedName(t *testing.T) {
	for _, s := range []string{"localhost", "LOCALHOST", "localhost.", "a.localhost", "metadata.google.internal", "Metadata.Google.Internal."} {
		if !BlockedName(s) {
			t.Errorf("%s not blocked", s)
		}
	}
	if BlockedName("example.com") || BlockedName("notlocalhost") {
		t.Error("public name blocked")
	}
}

func TestAllowedIsExactIgnoringCase(t *testing.T) {
	allowed := []string{"receiver", "hooks.example.com"}
	for _, h := range []string{"receiver", "RECEIVER", "Hooks.Example.com"} {
		if !Allowed(h, allowed) {
			t.Errorf("%s not allowed", h)
		}
	}
	for _, h := range []string{"receiver.", "xreceiver", "receiver.evil.com", "example.com", "evil.hooks.example.com", ""} {
		if Allowed(h, allowed) {
			t.Errorf("%s allowed", h)
		}
	}
}

func TestSign(t *testing.T) {
	body := []byte(`{"id":"x"}`)
	m := hmac.New(sha256.New, []byte("s3cret"))
	m.Write([]byte("1700000000." + string(body)))
	if got, want := Sign("s3cret", 1700000000, body), "sha256="+hex.EncodeToString(m.Sum(nil)); got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestOutcomeAndBackoff(t *testing.T) {
	code := func(n int) *int { return &n }
	base := 2 * time.Second
	cases := []struct {
		attempt int
		status  *int
		state   string
		retry   time.Duration
	}{
		{1, code(200), stateDelivered, 0},
		{3, code(204), stateDelivered, 0},
		{1, code(500), statePending, 2 * time.Second},
		{2, code(302), statePending, 4 * time.Second},
		{3, nil, statePending, 8 * time.Second},
		{4, code(199), statePending, 16 * time.Second},
		{5, code(500), stateFailed, 0},
		{5, code(200), stateDelivered, 0},
	}
	for _, c := range cases {
		state, retry := Outcome(c.attempt, c.status, base)
		if state != c.state || retry != c.retry {
			t.Errorf("attempt %d: got %s %v want %s %v", c.attempt, state, retry, c.state, c.retry)
		}
	}
}

// Addendum A: an owner manages every webhook; a lead only their own (another's is 404).
func TestManagerOwns(t *testing.T) {
	lead, other := "usr_a", "usr_b"
	owners := Webhook{}
	leads := Webhook{LeadUserID: &lead}
	others := Webhook{LeadUserID: &other}
	owner, m := Manager{}, Manager{LeadID: lead}
	if !owner.Owns(owners) || !owner.Owns(leads) || !owner.Owns(others) {
		t.Fatal("an owner manages every webhook")
	}
	if !m.Owns(leads) || m.Owns(others) || m.Owns(owners) {
		t.Fatal("a lead manages only their own")
	}
	if owner.Lead() != nil || m.Lead() == nil || *m.Lead() != lead {
		t.Fatal("Lead: nil for an owner's webhook, the lead's id for a lead's")
	}
}
