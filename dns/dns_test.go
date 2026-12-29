package dns

import (
	"errors"
	"fmt"
	"net/netip"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestRespond(t *testing.T) {
	lookup := func(name string, _, _ bool) ([]netip.Addr, error) {
		switch name {
		case "app.local":
			return []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("2001:db8::5")}, nil
		case "v4.local":
			return []netip.Addr{netip.MustParseAddr("10.0.0.6")}, nil
		case "broken.local":
			return nil, errors.New("network is unreachable")
		}
		return nil, errNotFound
	}

	tests := []struct {
		name    string
		qtype   dnsmessage.Type
		rcode   dnsmessage.RCode
		answers string
	}{
		{"app.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, "[TypeA]"},
		{"App.Home.Example.com.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, "[TypeA]"},
		{"app.home.example.com.", dnsmessage.TypeAAAA, dnsmessage.RCodeSuccess, "[TypeAAAA]"},
		{"app.home.example.com.", dnsmessage.TypeALL, dnsmessage.RCodeSuccess, "[TypeA TypeAAAA]"},
		{"app.home.example.com.", dnsmessage.TypeMX, dnsmessage.RCodeSuccess, "[]"},
		{"v4.home.example.com.", dnsmessage.TypeAAAA, dnsmessage.RCodeSuccess, "[]"},
		{"v4.home.example.com.", dnsmessage.TypeALL, dnsmessage.RCodeSuccess, "[TypeA]"},
		{"missing.home.example.com.", dnsmessage.TypeAAAA, dnsmessage.RCodeNameError, "[]"},
		{"home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, "[]"},
		{"missing.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeNameError, "[]"},
		{"a.app.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeNameError, "[]"},
		{"broken.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeServerFailure, "[]"},
		{"app.example.com.", dnsmessage.TypeA, dnsmessage.RCodeRefused, "[]"},
		{"apphome.example.com.", dnsmessage.TypeA, dnsmessage.RCodeRefused, "[]"},
	}
	for _, tt := range tests {
		t.Run(tt.name+tt.qtype.String(), func(t *testing.T) {
			q := dnsmessage.Question{Name: dnsmessage.MustNewName(tt.name), Type: tt.qtype, Class: dnsmessage.ClassINET}
			query, err := (&dnsmessage.Message{Header: dnsmessage.Header{ID: 42}, Questions: []dnsmessage.Question{q}}).Pack()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := respond(query, "home.example.com", "local", lookup)
			if err != nil {
				t.Fatal(err)
			}
			var resp dnsmessage.Message
			if err := resp.Unpack(raw); err != nil {
				t.Fatal(err)
			}
			if resp.ID != 42 || !resp.Response || resp.Questions[0] != q {
				t.Errorf("response does not match the query: %+v", resp)
			}
			types := []dnsmessage.Type{}
			for _, rr := range resp.Answers {
				types = append(types, rr.Header.Type)
			}
			if got := fmt.Sprint(types); resp.RCode != tt.rcode || got != tt.answers {
				t.Errorf("got %v with %s, want %v with %s", resp.RCode, got, tt.rcode, tt.answers)
			}
		})
	}
}
