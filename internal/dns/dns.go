// Package dns answers DNS for Forge's zone: <anything>.<cluster>.<zone> and
// <cluster>.<zone> are the address of the cluster's default Gateway. The
// local DNS server forwards the zone to Forge, so names follow the clusters
// without any records to keep in step.
package dns

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"github.com/miekg/dns"
)

// ttl is short, so a deleted cluster's names go away soon.
const ttl = 60

// Lookup returns the Gateway address of a cluster, and false when there is no
// such cluster.
type Lookup func(ctx context.Context, cluster string) (netip.Addr, bool)

type Server struct {
	zone   string // like "k8s.tunnelr.net.", lower case
	lookup Lookup
	log    logr.Logger
}

func New(zone string, lookup Lookup, log logr.Logger) *Server {
	return &Server{zone: dns.Fqdn(strings.ToLower(zone)), lookup: lookup, log: log}
}

// Run answers on addr, UDP and TCP, until ctx is done.
func (s *Server) Run(ctx context.Context, addr string) error {
	servers := []*dns.Server{
		{Addr: addr, Net: "udp", Handler: s},
		{Addr: addr, Net: "tcp", Handler: s},
	}
	errc := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { errc <- srv.ListenAndServe() }()
	}
	s.log.Info("answering DNS", "zone", s.zone, "address", addr)
	select {
	case <-ctx.Done():
	case err := <-errc:
		for _, srv := range servers {
			_ = srv.Shutdown()
		}
		return err
	}
	for _, srv := range servers {
		_ = srv.Shutdown()
	}
	return nil
}

func (s *Server) ServeDNS(w dns.ResponseWriter, req *dns.Msg) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := w.WriteMsg(s.answer(ctx, req)); err != nil && !errors.Is(err, net.ErrClosed) {
		s.log.V(1).Info("writing a DNS answer", "error", err.Error())
	}
}

// answer builds the reply to one query.
func (s *Server) answer(ctx context.Context, req *dns.Msg) *dns.Msg {
	m := new(dns.Msg)
	m.SetReply(req)
	m.Authoritative = true
	if req.Opcode != dns.OpcodeQuery || len(req.Question) != 1 {
		m.SetRcode(req, dns.RcodeNotImplemented)
		return m
	}
	q := req.Question[0]
	name := strings.ToLower(q.Name)
	if q.Qclass != dns.ClassINET {
		m.SetRcode(req, dns.RcodeRefused)
		return m
	}

	switch {
	case name == s.zone:
		// The zone itself: its SOA, and nothing else.
		if q.Qtype == dns.TypeSOA {
			m.Answer = append(m.Answer, s.soa())
		} else {
			m.Ns = append(m.Ns, s.soa())
		}
		return m
	case !strings.HasSuffix(name, "."+s.zone):
		m.Authoritative = false
		m.SetRcode(req, dns.RcodeRefused)
		return m
	}

	// The cluster is the label right before the zone.
	labels := dns.SplitDomainName(strings.TrimSuffix(name, "."+s.zone))
	cluster := labels[len(labels)-1]
	address, ok := s.lookup(ctx, cluster)
	if !ok {
		m.SetRcode(req, dns.RcodeNameError)
		m.Ns = append(m.Ns, s.soa())
		return m
	}
	if q.Qtype == dns.TypeA || q.Qtype == dns.TypeANY {
		m.Answer = append(m.Answer, &dns.A{
			Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl},
			A:   address.AsSlice(),
		})
		return m
	}
	// The name exists, but has no record of this type, like AAAA.
	m.Ns = append(m.Ns, s.soa())
	return m
}

// soa is the zone's SOA record, which also sets how long a "no such name" is
// cached.
func (s *Server) soa() dns.RR {
	return &dns.SOA{
		Hdr:     dns.RR_Header{Name: s.zone, Rrtype: dns.TypeSOA, Class: dns.ClassINET, Ttl: ttl},
		Ns:      "forge." + s.zone,
		Mbox:    "hostmaster." + s.zone,
		Serial:  1,
		Refresh: 3600,
		Retry:   600,
		Expire:  86400,
		Minttl:  ttl,
	}
}
