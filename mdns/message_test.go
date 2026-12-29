package mdns

import (
	"fmt"
	"net/netip"
	"slices"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

var (
	v4   = []netip.Addr{netip.MustParseAddr("10.0.0.5")}
	both = append(slices.Clone(v4), netip.MustParseAddr("2001:db8::5"))
)

func question(name string, t dnsmessage.Type, class dnsmessage.Class) dnsmessage.Question {
	return dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: t, Class: class}
}

func pack(t *testing.T, msg *dnsmessage.Message) []byte {
	t.Helper()
	data, err := msg.Pack()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func types(records []dnsmessage.Resource) string {
	var result []dnsmessage.Type
	for _, rr := range records {
		result = append(result, rr.Header.Type)
	}
	return fmt.Sprint(result)
}

func TestRespond(t *testing.T) {
	const in, qu = dnsmessage.ClassINET, dnsmessage.ClassINET | unicastResponse
	a, aaaa, https := dnsmessage.TypeA, dnsmessage.TypeAAAA, dnsmessage.Type(65)

	tests := []struct {
		name        string
		questions   []dnsmessage.Question
		addrs       []netip.Addr
		legacy      bool
		unicast     bool
		answers     string
		additionals string
	}{
		{"A", []dnsmessage.Question{question("app.local.", a, in)}, both, false, false, "[TypeA]", "[TypeAAAA 47]"},
		{"case", []dnsmessage.Question{question("App.LOCAL.", a, in)}, v4, false, false, "[TypeA]", "[47]"},
		{"unicast", []dnsmessage.Question{question("app.local.", a, qu)}, v4, false, true, "[TypeA]", "[47]"},
		{"mixed", []dnsmessage.Question{question("app.local.", a, qu), question("app.local.", aaaa, in)}, both, false, false, "[TypeA TypeAAAA]", "[47]"},
		{"ANY", []dnsmessage.Question{question("app.local.", dnsmessage.TypeALL, in)}, both, false, false, "[TypeA TypeAAAA]", "[47]"},
		{"no AAAA", []dnsmessage.Question{question("app.local.", aaaa, in)}, v4, false, false, "[47]", "[TypeA]"},
		{"HTTPS", []dnsmessage.Question{question("app.local.", https, in)}, v4, false, false, "[47]", "[TypeA]"},
		{"legacy", []dnsmessage.Question{question("app.local.", a, in)}, both, true, true, "[TypeA]", "[]"},
		{"legacy no AAAA", []dnsmessage.Question{question("app.local.", aaaa, in)}, v4, true, true, "[]", "[]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query := pack(t, &dnsmessage.Message{Header: dnsmessage.Header{ID: 42}, Questions: tt.questions})
			got := respond(query, []string{"other.local.", "app.local."}, tt.addrs, tt.legacy)
			if len(got) != 1 {
				t.Fatalf("got %d responses, want 1", len(got))
			}
			var msg dnsmessage.Message
			if err := msg.Unpack(pack(t, got[0].msg)); err != nil {
				t.Fatal(err)
			}
			if got[0].unicast != tt.unicast || types(msg.Answers) != tt.answers || types(msg.Additionals) != tt.additionals {
				t.Errorf("got unicast=%v %s %s", got[0].unicast, types(msg.Answers), types(msg.Additionals))
			}
			if wantID := map[bool]uint16{true: 42}[tt.unicast]; msg.ID != wantID || !msg.Response || !msg.Authoritative {
				t.Errorf("unexpected header %+v", msg.Header)
			}
			if tt.legacy != slices.Equal(msg.Questions, tt.questions) {
				t.Errorf("unexpected questions %v", msg.Questions)
			}
			for _, rr := range msg.Answers {
				if flush := rr.Header.Class&cacheFlush != 0; flush == tt.legacy || (tt.legacy && rr.Header.TTL > 10) {
					t.Errorf("unexpected record header %+v", rr.Header)
				}
			}
		})
	}
}

func TestRespondManyQuestions(t *testing.T) {
	var names []string
	msg := &dnsmessage.Message{}
	for i := range 20 {
		names = append(names, fmt.Sprintf("app%d.local.", i))
		msg.Questions = append(msg.Questions, question(names[i], dnsmessage.TypeA, dnsmessage.ClassINET))
	}
	if got := respond(pack(t, msg), names, v4, false); len(got) != len(names) {
		t.Errorf("got %d responses, want %d", len(got), len(names))
	}
}

func TestRespondIgnores(t *testing.T) {
	q := []dnsmessage.Question{question("app.local.", dnsmessage.TypeA, dnsmessage.ClassINET)}
	for name, query := range map[string][]byte{
		"unknown name": pack(t, &dnsmessage.Message{Questions: []dnsmessage.Question{question("nope.local.", dnsmessage.TypeA, dnsmessage.ClassINET)}}),
		"response":     pack(t, &dnsmessage.Message{Header: dnsmessage.Header{Response: true}, Questions: q}),
		"garbage":      []byte("garbage"),
	} {
		if got := respond(query, []string{"app.local."}, v4, false); len(got) != 0 {
			t.Errorf("%s: got %d responses, want none", name, len(got))
		}
	}
}

func TestNSEC(t *testing.T) {
	for _, tt := range []struct {
		addrs []netip.Addr
		want  string
	}{
		{v4, "\x03app\x05local\x00\x00\x01\x40"},
		{both, "\x03app\x05local\x00\x00\x04\x40\x00\x00\x08"},
	} {
		if got := string(nsecRecord("app.local.", tt.addrs).Body.(*dnsmessage.UnknownResource).Data); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}
