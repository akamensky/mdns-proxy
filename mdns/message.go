package mdns

import (
	"net/netip"
	"slices"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	recordTTL       = 120 // seconds, recommended for host names
	legacyRecordTTL = 10  // seconds, for clients which do not see later changes

	// The top bit of the class has a special meaning in mDNS
	unicastResponse = 1 << 15 // in questions: the answer may be sent by unicast
	cacheFlush      = 1 << 15 // in records: replaces what was known before

	typeNSEC = dnsmessage.Type(47)
)

type response struct {
	msg     *dnsmessage.Message
	unicast bool
}

// respond returns the answers to a query, one message for each known name.
// legacy is set for clients which are regular DNS resolvers, not aware of mDNS.
func respond(query []byte, names []string, addrs []netip.Addr, legacy bool) []response {
	var p dnsmessage.Parser
	header, err := p.Start(query)
	if err != nil || header.Response || header.OpCode != 0 {
		return nil
	}
	questions, err := p.AllQuestions()
	if err != nil {
		return nil
	}

	var result []response
	for _, name := range names {
		var asked []dnsmessage.Question
		unicast := true
		for _, q := range questions {
			class := q.Class &^ unicastResponse
			if strings.ToLower(q.Name.String()) != name || (class != dnsmessage.ClassINET && class != dnsmessage.ClassANY) {
				continue
			}
			asked = append(asked, q)
			unicast = unicast && q.Class&unicastResponse != 0
		}
		if len(asked) == 0 {
			continue
		}

		msg := &dnsmessage.Message{Header: dnsmessage.Header{Response: true, Authoritative: true}}
		wanted := func(t dnsmessage.Type) bool {
			return slices.ContainsFunc(asked, func(q dnsmessage.Question) bool {
				return q.Type == t || q.Type == dnsmessage.TypeALL
			})
		}
		if legacy {
			msg.ID = header.ID
			msg.Questions = asked
			for _, rr := range addressRecords(name, addrs, legacyRecordTTL, 0) {
				if wanted(rr.Header.Type) {
					msg.Answers = append(msg.Answers, rr)
				}
			}
			result = append(result, response{msg, true})
			continue
		}

		if unicast {
			msg.ID = header.ID
		}
		for _, rr := range addressRecords(name, addrs, recordTTL, cacheFlush) {
			if wanted(rr.Header.Type) {
				msg.Answers = append(msg.Answers, rr)
			} else {
				msg.Additionals = append(msg.Additionals, rr)
			}
		}
		// Tells which types exist, so that clients do not wait for the others
		if len(msg.Answers) == 0 {
			msg.Answers = append(msg.Answers, nsecRecord(name, addrs))
		} else {
			msg.Additionals = append(msg.Additionals, nsecRecord(name, addrs))
		}
		result = append(result, response{msg, unicast})
	}
	return result
}

// announcement publishes the addresses of a name without being asked
func announcement(name string, addrs []netip.Addr) *dnsmessage.Message {
	return &dnsmessage.Message{
		Header:      dnsmessage.Header{Response: true, Authoritative: true},
		Answers:     addressRecords(name, addrs, recordTTL, cacheFlush),
		Additionals: []dnsmessage.Resource{nsecRecord(name, addrs)},
	}
}

// goodbye makes clients forget the addresses of a name
func goodbye(name string, addrs []netip.Addr) *dnsmessage.Message {
	return &dnsmessage.Message{
		Header:  dnsmessage.Header{Response: true, Authoritative: true},
		Answers: addressRecords(name, addrs, 0, cacheFlush),
	}
}

func addressRecords(name string, addrs []netip.Addr, ttl uint32, classFlags dnsmessage.Class) []dnsmessage.Resource {
	var result []dnsmessage.Resource
	for _, addr := range addrs {
		rr := dnsmessage.Resource{Header: dnsmessage.ResourceHeader{
			Name:  dnsmessage.MustNewName(name),
			Class: dnsmessage.ClassINET | classFlags,
			TTL:   ttl,
		}}
		if addr.Is4() {
			rr.Header.Type = dnsmessage.TypeA
			rr.Body = &dnsmessage.AResource{A: addr.As4()}
		} else {
			rr.Header.Type = dnsmessage.TypeAAAA
			rr.Body = &dnsmessage.AAAAResource{AAAA: addr.As16()}
		}
		result = append(result, rr)
	}
	return result
}

// nsecRecord lists the record types which exist for a name (RFC 6762, section 6.1)
func nsecRecord(name string, addrs []netip.Addr) dnsmessage.Resource {
	var data []byte
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		data = append(data, byte(len(label)))
		data = append(data, label...)
	}
	data = append(data, 0)

	// One bit per type, starting from the highest bit of the first byte
	bitmap := make([]byte, dnsmessage.TypeAAAA/8+1)
	for _, addr := range addrs {
		t := dnsmessage.TypeAAAA
		if addr.Is4() {
			t = dnsmessage.TypeA
		}
		bitmap[t/8] |= 0x80 >> (t % 8)
	}
	for len(bitmap) > 1 && bitmap[len(bitmap)-1] == 0 {
		bitmap = bitmap[:len(bitmap)-1]
	}
	data = append(data, 0, byte(len(bitmap)))
	data = append(data, bitmap...)

	return dnsmessage.Resource{
		Header: dnsmessage.ResourceHeader{
			Name:  dnsmessage.MustNewName(name),
			Type:  typeNSEC,
			Class: dnsmessage.ClassINET | cacheFlush,
			TTL:   recordTTL,
		},
		Body: &dnsmessage.UnknownResource{Type: typeNSEC, Data: data},
	}
}
