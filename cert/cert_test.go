package cert

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNeedsRenewal(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := &x509.Certificate{NotBefore: start, NotAfter: start.AddDate(0, 0, 90)}
	for days, want := range map[int]bool{0: false, 59: false, 61: true, 91: true} {
		if got := needsRenewal(c, start.AddDate(0, 0, days)); got != want {
			t.Errorf("after %d days: got %v, want %v", days, got, want)
		}
	}
}

func TestAccountKeyIsKept(t *testing.T) {
	m := &Manager{dir: t.TempDir()}
	first, err := m.accountKey()
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.accountKey()
	if err != nil {
		t.Fatal(err)
	}
	if !first.Public().(*ecdsa.PublicKey).Equal(second.Public()) {
		t.Error("got a different key")
	}
	info, err := os.Stat(filepath.Join(m.dir, "account.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("got mode %v, want 0600", info.Mode().Perm())
	}
}

func TestCloudflare(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.String())
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"success":false,"errors":[{"code":9109,"message":"Invalid access token"}],"result":null}`))
			return
		}
		switch {
		case r.URL.Path == "/zones" && r.URL.Query().Get("name") == "example.com":
			w.Write([]byte(`{"success":true,"result":[{"id":"z1"}]}`))
		case r.URL.Path == "/zones":
			w.Write([]byte(`{"success":true,"result":[]}`))
		case r.Method == http.MethodPost:
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["type"] != "TXT" || body["name"] != "_acme-challenge.home.example.com" || body["content"] != "value" {
				t.Errorf("unexpected record %v", body)
			}
			w.Write([]byte(`{"success":true,"result":{"id":"r1"}}`))
		default:
			w.Write([]byte(`{"success":true,"result":{"id":"r1"}}`))
		}
	}))
	defer server.Close()

	c := &cloudflare{token: "secret", baseURL: server.URL, client: server.Client()}
	remove, err := c.addTXT(context.Background(), "_acme-challenge.home.example.com", "value")
	if err != nil {
		t.Fatal(err)
	}
	if err := remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := "GET /zones?name=_acme-challenge.home.example.com,GET /zones?name=home.example.com,GET /zones?name=example.com," +
		"POST /zones/z1/dns_records,DELETE /zones/z1/dns_records/r1"
	if got := strings.Join(calls, ","); got != want {
		t.Errorf("got calls %s\nwant %s", got, want)
	}

	if _, err := c.addTXT(context.Background(), "_acme-challenge.home.example.org", "value"); err == nil || !strings.Contains(err.Error(), "no Cloudflare zone") {
		t.Errorf("unknown zone: got error %v", err)
	}
	c.token = "wrong"
	if _, err := c.addTXT(context.Background(), "_acme-challenge.home.example.com", "value"); err == nil || !strings.Contains(err.Error(), "Invalid access token") {
		t.Errorf("wrong token: got error %v", err)
	}
}
