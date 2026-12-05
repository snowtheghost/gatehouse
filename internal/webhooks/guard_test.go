package webhooks

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
)

// fakeGuard resolves from a table and records the addresses it was asked to dial.
func fakeGuard(allowed []string, dns map[string][]string, dialed *[]string) Guard {
	return Guard{
		allowed: allowed,
		lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, s := range dns[host] {
				out = append(out, netip.MustParseAddr(s))
			}
			if len(out) == 0 {
				return nil, errors.New("no such host")
			}
			return out, nil
		},
		dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			*dialed = append(*dialed, addr)
			c, _ := net.Pipe()
			return c, nil
		},
	}
}

func TestRegistrationCheck(t *testing.T) {
	var dialed []string
	g := fakeGuard([]string{"receiver"}, map[string][]string{
		"public.test":   {"93.184.216.34"},
		"mixed.test":    {"93.184.216.34", "10.0.0.1"}, // every address must be public
		"private.test":  {"192.168.1.1"},
		"metadata.test": {"169.254.169.254"},
		"v6.test":       {"2001:4860:4860::8888", "::1"},
		"receiver":      {"172.18.0.5"},
		"receiver.":     {"172.18.0.5"}, // not the allowed name: exact match only
	}, &dialed)
	ctx := context.Background()
	for _, h := range []string{"public.test", "unresolvable.test", "RECEIVER", "8.8.8.8"} {
		if err := g.CheckRegistration(ctx, h); err != nil {
			t.Errorf("%s refused: %v", h, err)
		}
	}
	for _, h := range []string{"mixed.test", "private.test", "metadata.test", "v6.test", "localhost", "metadata.google.internal",
		"127.0.0.1", "::1", "::ffff:127.0.0.1", "fe80::1%eth0", "receiver."} {
		if err := g.CheckRegistration(ctx, h); !errors.Is(err, errBlocked) {
			t.Errorf("%s: got %v, want blocked", h, err)
		}
	}
	if len(dialed) != 0 {
		t.Fatalf("registration dialed %v", dialed)
	}
}

// The dialer connects to the address it checked, by IP, never by name; a rebinding answer
// (public at registration, private at delivery) is refused without dialing.
func TestDialConnectsOnlyToCheckedAddress(t *testing.T) {
	var dialed []string
	dns := map[string][]string{"hook.test": {"93.184.216.34"}, "receiver": {"172.18.0.5"}}
	g := fakeGuard([]string{"receiver"}, dns, &dialed)
	ctx := context.Background()
	if _, err := g.DialContext(ctx, "tcp", "hook.test:443"); err != nil {
		t.Fatal(err)
	}
	dns["hook.test"] = []string{"127.0.0.1"} // rebinding
	if _, err := g.DialContext(ctx, "tcp", "hook.test:443"); !errors.Is(err, errBlocked) {
		t.Fatalf("rebound host: got %v", err)
	}
	if _, err := g.DialContext(ctx, "tcp", "[::1]:80"); !errors.Is(err, errBlocked) {
		t.Fatalf("::1: got %v", err)
	}
	if _, err := g.DialContext(ctx, "tcp", "receiver:8080"); err != nil {
		t.Fatal(err)
	}
	want := []string{"93.184.216.34:443", "receiver:8080"}
	if len(dialed) != 2 || dialed[0] != want[0] || dialed[1] != want[1] {
		t.Fatalf("dialed %v, want %v", dialed, want)
	}
}
