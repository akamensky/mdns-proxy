// Package dns answers unicast DNS queries for a regular domain by looking the
// name up over mDNS, e.g. name.home.example.com is answered with the address
// of name.local. This makes mDNS names usable where multicast does not reach,
// such as over a VPN.
package dns

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	answerTTL     = 30 // seconds, short because services may move between hosts
	lookupTimeout = time.Second
	lookupRetry   = 250 * time.Millisecond
	lookupGrace   = 50 * time.Millisecond // for further answers after the first one
	maxPacketSize = 9000
)

var (
	mdnsAddr    = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	errNotFound = errors.New("name not found")
)

type lookupFunc func(name string, wantIPv4, wantIPv6 bool) ([]netip.Addr, error)

// Serve listens on listenAddr (UDP) and answers queries for names directly
// under dnsSuffix by resolving them under localSuffix. It only returns on error.
func Serve(listenAddr, dnsSuffix, localSuffix string) error {
	conn, err := listen(listenAddr)
	if err != nil {
		return fmt.Errorf("failed to start DNS server: %w", err)
	}
	defer conn.close()

	slog.Info(fmt.Sprintf("Answering DNS for *.%s on %s", dnsSuffix, listenAddr))

	buf := make([]byte, maxPacketSize)
	for {
		n, client, local, err := conn.read(buf)
		if err != nil {
			return fmt.Errorf("failed to read DNS query: %w", err)
		}
		query := append([]byte(nil), buf[:n]...)
		go func() {
			resp, err := respond(query, dnsSuffix, localSuffix, lookupMDNS)
			if err != nil {
				return // not a DNS query, nothing to answer
			}
			if err := conn.write(resp, client, local); err != nil {
				slog.Error("Failed to send DNS response", slog.String("error", err.Error()))
			}
		}()
	}
}

func respond(query []byte, dnsSuffix, localSuffix string, lookup lookupFunc) ([]byte, error) {
	var p dnsmessage.Parser
	header, err := p.Start(query)
	if err != nil {
		return nil, err
	}
	if header.Response {
		return nil, errors.New("not a query")
	}
	q, err := p.Question()
	if err != nil {
		return nil, err
	}

	msg := dnsmessage.Message{
		Header: dnsmessage.Header{
			ID:               header.ID,
			Response:         true,
			OpCode:           header.OpCode,
			Authoritative:    true,
			RecursionDesired: header.RecursionDesired,
		},
		Questions: []dnsmessage.Question{q},
	}

	name := strings.ToLower(strings.TrimSuffix(q.Name.String(), "."))
	label, inZone := strings.CutSuffix(name, "."+dnsSuffix)

	switch {
	case header.OpCode != 0:
		msg.RCode = dnsmessage.RCodeNotImplemented
	case name == dnsSuffix:
		// The domain itself exists but has no records
	case !inZone || q.Class != dnsmessage.ClassINET:
		msg.Authoritative = false
		msg.RCode = dnsmessage.RCodeRefused
	case strings.Contains(label, "."):
		msg.RCode = dnsmessage.RCodeNameError
	case q.Type != dnsmessage.TypeA && q.Type != dnsmessage.TypeAAAA && q.Type != dnsmessage.TypeALL:
		// There are only addresses. This is an empty answer rather than "no such
		// name", as the latter would make clients give up on the addresses too.
	default:
		wantIPv4, wantIPv6 := q.Type != dnsmessage.TypeAAAA, q.Type != dnsmessage.TypeA
		addrs, err := lookup(label+"."+localSuffix, wantIPv4, wantIPv6)
		if errors.Is(err, errNotFound) {
			msg.RCode = dnsmessage.RCodeNameError
			break
		}
		if err != nil {
			slog.Error("mDNS lookup failed", slog.String("name", name), slog.String("error", err.Error()))
			msg.RCode = dnsmessage.RCodeServerFailure
			break
		}
		for _, addr := range addrs {
			rr := dnsmessage.Resource{Header: dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: answerTTL}}
			switch {
			case addr.Is4() && wantIPv4:
				rr.Body = &dnsmessage.AResource{A: addr.As4()}
			case addr.Is6() && wantIPv6:
				rr.Body = &dnsmessage.AAAAResource{AAAA: addr.As16()}
			default:
				continue
			}
			msg.Answers = append(msg.Answers, rr)
		}
	}

	return msg.Pack()
}

// lookupMDNS asks for the addresses of name over mDNS. It returns as soon as it
// has the wanted kinds of addresses, or shortly after the first answer if the
// name does not have them. The query only goes out via the default route, as
// asking on every interface could return an address of a Docker bridge.
func lookupMDNS(name string, wantIPv4, wantIPv6 bool) ([]netip.Addr, error) {
	qname, err := dnsmessage.NewName(name + ".")
	if err != nil {
		return nil, errNotFound
	}
	// Always ask for both, to tell a name without the wanted kind of address
	// from one which does not exist
	query, err := (&dnsmessage.Message{
		Questions: []dnsmessage.Question{
			{Name: qname, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET},
			{Name: qname, Type: dnsmessage.TypeAAAA, Class: dnsmessage.ClassINET},
		},
	}).Pack()
	if err != nil {
		return nil, err
	}

	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	var found []netip.Addr
	exists := false
	buf := make([]byte, maxPacketSize)
	for deadline := time.Now().Add(lookupTimeout); !exists && time.Now().Before(deadline); {
		if _, err := conn.WriteToUDP(query, mdnsAddr); err != nil {
			return nil, err
		}
		for wait := time.Now().Add(lookupRetry); ; {
			if err := conn.SetReadDeadline(wait); err != nil {
				return nil, err
			}
			n, _, err := conn.ReadFromUDP(buf)
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				break
			}
			if err != nil {
				return nil, err
			}
			addrs := findAddresses(buf[:n], qname.String())
			if len(addrs) == 0 {
				continue
			}
			if !exists {
				exists = true
				wait = time.Now().Add(lookupGrace)
			}
			for _, addr := range addrs {
				// Link-local IPv6 addresses are of no use outside of mDNS
				if !(addr.Is6() && addr.IsLinkLocalUnicast()) && !slices.Contains(found, addr) {
					found = append(found, addr)
				}
			}
			if (!wantIPv4 || slices.ContainsFunc(found, netip.Addr.Is4)) && (!wantIPv6 || slices.ContainsFunc(found, netip.Addr.Is6)) {
				return found, nil
			}
		}
	}
	if !exists {
		return nil, errNotFound
	}
	return found, nil
}

func findAddresses(packet []byte, name string) []netip.Addr {
	var msg dnsmessage.Message
	if err := msg.Unpack(packet); err != nil || !msg.Response {
		return nil
	}
	var result []netip.Addr
	for _, rr := range append(msg.Answers, msg.Additionals...) {
		if !strings.EqualFold(rr.Header.Name.String(), name) {
			continue
		}
		switch body := rr.Body.(type) {
		case *dnsmessage.AResource:
			result = append(result, netip.AddrFrom4(body.A))
		case *dnsmessage.AAAAResource:
			result = append(result, netip.AddrFrom16(body.AAAA))
		}
	}
	return result
}
