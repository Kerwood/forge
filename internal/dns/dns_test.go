package dns

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/miekg/dns"
)

func testServer() *Server {
	clusters := map[string]netip.Addr{"kiwi": netip.MustParseAddr("10.0.101.1")}
	return New("K8s.Tunnelr.net", func(_ context.Context, c string) (netip.Addr, bool) {
		a, ok := clusters[c]
		return a, ok
	}, logr.Discard())
}

func query(name string, qtype uint16) *dns.Msg {
	m := new(dns.Msg)
	m.SetQuestion(name, qtype)
	return m
}

func TestAnswer(t *testing.T) {
	s := testServer()
	cases := []struct {
		name    string
		qtype   uint16
		rcode   int
		address string // the A record, if any
		soa     bool   // an SOA in the authority section
	}{
		{"hubble.kiwi.k8s.tunnelr.net.", dns.TypeA, dns.RcodeSuccess, "10.0.101.1", false},
		{"a.b.kiwi.k8s.tunnelr.net.", dns.TypeA, dns.RcodeSuccess, "10.0.101.1", false},
		{"kiwi.k8s.tunnelr.net.", dns.TypeA, dns.RcodeSuccess, "10.0.101.1", false},
		{"Hubble.KIWI.k8s.tunnelr.net.", dns.TypeA, dns.RcodeSuccess, "10.0.101.1", false},
		// The name exists, but has no IPv6 address.
		{"hubble.kiwi.k8s.tunnelr.net.", dns.TypeAAAA, dns.RcodeSuccess, "", true},
		{"hubble.apple.k8s.tunnelr.net.", dns.TypeA, dns.RcodeNameError, "", true},
		{"k8s.tunnelr.net.", dns.TypeA, dns.RcodeSuccess, "", true},
		// Not Forge's zone.
		{"example.com.", dns.TypeA, dns.RcodeRefused, "", false},
		{"xk8s.tunnelr.net.", dns.TypeA, dns.RcodeRefused, "", false},
	}
	for _, tc := range cases {
		m := s.answer(context.Background(), query(tc.name, tc.qtype))
		if m.Rcode != tc.rcode {
			t.Errorf("%s %s: rcode %s, want %s", tc.name, dns.TypeToString[tc.qtype], dns.RcodeToString[m.Rcode], dns.RcodeToString[tc.rcode])
		}
		got := ""
		if len(m.Answer) == 1 {
			if a, ok := m.Answer[0].(*dns.A); ok {
				got = a.A.String()
				if a.Hdr.Name != tc.name {
					t.Errorf("%s: answered for %s", tc.name, a.Hdr.Name)
				}
			}
		}
		if got != tc.address {
			t.Errorf("%s %s: address %q, want %q", tc.name, dns.TypeToString[tc.qtype], got, tc.address)
		}
		if soa := len(m.Ns) == 1; soa != tc.soa {
			t.Errorf("%s %s: SOA in authority %v, want %v", tc.name, dns.TypeToString[tc.qtype], soa, tc.soa)
		}
	}
}

func TestSOA(t *testing.T) {
	m := testServer().answer(context.Background(), query("k8s.tunnelr.net.", dns.TypeSOA))
	if len(m.Answer) != 1 || m.Answer[0].Header().Rrtype != dns.TypeSOA {
		t.Fatalf("want one SOA, got %v", m.Answer)
	}
}

// The server answers over the network, UDP and TCP.
func TestRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := testServer()
	errc := make(chan error, 1)
	go func() { errc <- s.Run(ctx, "127.0.0.1:15353") }()
	for _, network := range []string{"udp", "tcp"} {
		c := &dns.Client{Net: network}
		var r *dns.Msg
		var err error
		for range 50 { // until it listens
			if r, _, err = c.Exchange(query("x.kiwi.k8s.tunnelr.net.", dns.TypeA), "127.0.0.1:15353"); err == nil {
				break
			}
			select {
			case err := <-errc:
				t.Fatal(err)
			default:
			}
			<-timeAfter()
		}
		if err != nil {
			t.Fatalf("%s: %v", network, err)
		}
		if len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() != "10.0.101.1" {
			t.Errorf("%s: got %v", network, r.Answer)
		}
	}
}

func timeAfter() <-chan time.Time { return time.After(20 * time.Millisecond) }
