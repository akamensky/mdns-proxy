package dns

import (
	"errors"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestRespond(t *testing.T) {
	lookup := func(name string) ([4]byte, error) {
		switch name {
		case "app.local":
			return [4]byte{10, 0, 0, 5}, nil
		case "broken.local":
			return [4]byte{}, errors.New("network is unreachable")
		}
		return [4]byte{}, errNotFound
	}

	tests := []struct {
		name    string
		qtype   dnsmessage.Type
		rcode   dnsmessage.RCode
		answers int
	}{
		{"app.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, 1},
		{"App.Home.Example.com.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, 1},
		{"app.home.example.com.", dnsmessage.TypeAAAA, dnsmessage.RCodeSuccess, 0},
		{"home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeSuccess, 0},
		{"missing.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeNameError, 0},
		{"a.app.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeNameError, 0},
		{"broken.home.example.com.", dnsmessage.TypeA, dnsmessage.RCodeServerFailure, 0},
		{"app.example.com.", dnsmessage.TypeA, dnsmessage.RCodeRefused, 0},
		{"apphome.example.com.", dnsmessage.TypeA, dnsmessage.RCodeRefused, 0},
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
			if resp.RCode != tt.rcode || len(resp.Answers) != tt.answers {
				t.Errorf("got %v with %d answers, want %v with %d", resp.RCode, len(resp.Answers), tt.rcode, tt.answers)
			}
		})
	}
}
