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
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	answerTTL     = 30 // seconds, short because services may move between hosts
	lookupTimeout = time.Second
	lookupRetry   = 250 * time.Millisecond
	maxPacketSize = 9000
)

var (
	mdnsAddr    = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	errNotFound = errors.New("name not found")
)

type lookupFunc func(name string) ([4]byte, error)

// Serve listens on listenAddr (UDP) and answers queries for names directly
// under dnsSuffix by resolving them under localSuffix. It only returns on error.
func Serve(listenAddr, dnsSuffix, localSuffix string) error {
	conn, err := net.ListenPacket("udp4", listenAddr)
	if err != nil {
		return fmt.Errorf("failed to start DNS server: %w", err)
	}
	defer conn.Close()

	slog.Info(fmt.Sprintf("Answering DNS for *.%s on %s", dnsSuffix, listenAddr))

	buf := make([]byte, maxPacketSize)
	for {
		n, src, err := conn.ReadFrom(buf)
		if err != nil {
			return fmt.Errorf("failed to read DNS query: %w", err)
		}
		query := append([]byte(nil), buf[:n]...)
		go func() {
			resp, err := respond(query, dnsSuffix, localSuffix, lookupMDNS)
			if err != nil {
				return // not a DNS query, nothing to answer
			}
			if _, err := conn.WriteTo(resp, src); err != nil {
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
	case q.Type != dnsmessage.TypeA && q.Type != dnsmessage.TypeALL:
		// Only IPv4 is served. An empty answer rather than "no such name", as
		// the latter would make clients give up on the A record as well.
	default:
		ip, err := lookup(label + "." + localSuffix)
		if errors.Is(err, errNotFound) {
			msg.RCode = dnsmessage.RCodeNameError
			break
		}
		if err != nil {
			slog.Error("mDNS lookup failed", slog.String("name", name), slog.String("error", err.Error()))
			msg.RCode = dnsmessage.RCodeServerFailure
			break
		}
		msg.Answers = []dnsmessage.Resource{{
			Header: dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: answerTTL},
			Body:   &dnsmessage.AResource{A: ip},
		}}
	}

	return msg.Pack()
}

// lookupMDNS asks for the IPv4 address of name over mDNS. It uses its own socket
// instead of the mDNS server's connection: that one gets restarted whenever
// services change, and it queries every interface, so it may return an address
// of a Docker bridge. Here the query only goes out via the default route.
func lookupMDNS(name string) ([4]byte, error) {
	var none [4]byte

	qname, err := dnsmessage.NewName(name + ".")
	if err != nil {
		return none, errNotFound
	}
	query, err := (&dnsmessage.Message{
		Questions: []dnsmessage.Question{{Name: qname, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}},
	}).Pack()
	if err != nil {
		return none, err
	}

	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return none, err
	}
	defer conn.Close()

	buf := make([]byte, maxPacketSize)
	for deadline := time.Now().Add(lookupTimeout); time.Now().Before(deadline); {
		if _, err := conn.WriteToUDP(query, mdnsAddr); err != nil {
			return none, err
		}
		if err := conn.SetReadDeadline(time.Now().Add(lookupRetry)); err != nil {
			return none, err
		}
		for {
			n, _, err := conn.ReadFromUDP(buf)
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				break
			}
			if err != nil {
				return none, err
			}
			if ip, ok := findA(buf[:n], qname.String()); ok {
				return ip, nil
			}
		}
	}
	return none, errNotFound
}

func findA(packet []byte, name string) ([4]byte, bool) {
	var msg dnsmessage.Message
	if err := msg.Unpack(packet); err != nil || !msg.Response {
		return [4]byte{}, false
	}
	for _, rr := range msg.Answers {
		if a, ok := rr.Body.(*dnsmessage.AResource); ok && strings.EqualFold(rr.Header.Name.String(), name) {
			return a.A, true
		}
	}
	return [4]byte{}, false
}
