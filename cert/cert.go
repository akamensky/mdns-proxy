// Package cert gets a wildcard certificate for a domain from an ACME certificate
// authority, such as Let's Encrypt, and keeps it renewed. It proves control of
// the domain with temporary DNS records at Cloudflare, so nothing has to be
// reachable from the internet.
package cert

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme"
)

const (
	checkInterval = time.Hour        // between checks if the certificate has to be renewed
	retryInterval = 30 * time.Minute // after a failure, authorities limit how many are allowed
	obtainTimeout = 10 * time.Minute
)

var errNoCertificate = errors.New("no certificate yet")

// dnsProvider creates TXT records in public DNS
type dnsProvider interface {
	// addTXT returns a function which removes the record again
	addTXT(ctx context.Context, name, value string) (remove func(context.Context) error, err error)
}

// Manager holds the certificate for *.domain
type Manager struct {
	domain           string
	dir              string
	directoryURL     string
	dns              dnsProvider
	propagationDelay time.Duration // for new records to reach all DNS servers of the domain
	current          atomic.Pointer[tls.Certificate]
}

// New returns a Manager for *.domain which keeps its files in dir. Using it means
// agreeing to the terms of the certificate authority.
func New(domain, dir, directoryURL, cloudflareToken string) *Manager {
	return &Manager{
		domain:           domain,
		dir:              dir,
		directoryURL:     directoryURL,
		dns:              newCloudflare(cloudflareToken),
		propagationDelay: 20 * time.Second,
	}
}

// Run gets and renews the certificate. It calls ready once there is one.
func (m *Manager) Run(ready func()) {
	if c, err := m.load(); err == nil {
		m.current.Store(c)
		slog.Info(fmt.Sprintf("Using certificate for *.%s, valid until %s", m.domain, c.Leaf.NotAfter.Format(time.DateOnly)))
		ready()
	} else if !errors.Is(err, os.ErrNotExist) {
		slog.Warn("Failed to load certificate, getting a new one", slog.String("error", err.Error()))
	}

	for {
		c := m.current.Load()
		if c != nil && !needsRenewal(c.Leaf, time.Now()) {
			time.Sleep(checkInterval)
			continue
		}

		slog.Info(fmt.Sprintf("Getting certificate for *.%s", m.domain))
		ctx, cancel := context.WithTimeout(context.Background(), obtainTimeout)
		renewed, err := m.obtain(ctx)
		cancel()
		if err != nil {
			slog.Error(fmt.Sprintf("Failed to get certificate, trying again in %s", retryInterval), slog.String("error", err.Error()))
			time.Sleep(retryInterval)
			continue
		}
		m.current.Store(renewed)
		slog.Info(fmt.Sprintf("Got certificate for *.%s, valid until %s", m.domain, renewed.Leaf.NotAfter.Format(time.DateOnly)))
		if c == nil {
			ready()
		}
	}
}

// GetCertificate is for use in tls.Config
func (m *Manager) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	if c := m.current.Load(); c != nil {
		return c, nil
	}
	return nil, errNoCertificate
}

// needsRenewal is true in the last third of the lifetime
func needsRenewal(c *x509.Certificate, now time.Time) bool {
	return now.After(c.NotAfter.Add(-c.NotAfter.Sub(c.NotBefore) / 3))
}

func (m *Manager) certFile() string { return filepath.Join(m.dir, m.domain+".pem") }

// load reads the certificate, whose file also holds the key
func (m *Manager) load() (*tls.Certificate, error) {
	data, err := os.ReadFile(m.certFile())
	if err != nil {
		return nil, err
	}
	return m.parse(data)
}

func (m *Manager) parse(data []byte) (*tls.Certificate, error) {
	c, err := tls.X509KeyPair(data, data)
	if err != nil {
		return nil, err
	}
	if c.Leaf, err = x509.ParseCertificate(c.Certificate[0]); err != nil {
		return nil, err
	}
	if err := c.Leaf.VerifyHostname("any." + m.domain); err != nil {
		return nil, err
	}
	return &c, nil
}

func (m *Manager) obtain(ctx context.Context) (*tls.Certificate, error) {
	// Fail before asking for a certificate which could not be kept
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return nil, err
	}
	accountKey, err := m.accountKey()
	if err != nil {
		return nil, fmt.Errorf("account key: %w", err)
	}

	client := &acme.Client{Key: accountKey, DirectoryURL: m.directoryURL, UserAgent: "mdns-proxy"}
	if _, err := client.Register(ctx, &acme.Account{}, acme.AcceptTOS); err != nil && !errors.Is(err, acme.ErrAccountAlreadyExists) {
		return nil, fmt.Errorf("register account: %w", err)
	}

	name := "*." + m.domain
	order, err := client.AuthorizeOrder(ctx, acme.DomainIDs(name))
	if err != nil {
		return nil, fmt.Errorf("create order: %w", err)
	}
	for _, url := range order.AuthzURLs {
		if err := m.authorize(ctx, client, url); err != nil {
			return nil, fmt.Errorf("prove control of the domain: %w", err)
		}
	}
	orderURL := order.URI // missing in later responses of some authorities
	if order, err = client.WaitOrder(ctx, orderURL); err != nil {
		return nil, fmt.Errorf("wait for order: %w", err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{DNSNames: []string{name}}, key)
	if err != nil {
		return nil, err
	}
	chain, _, err := client.CreateOrderCert(ctx, order.FinalizeURL, csr, true)
	if err != nil {
		// This fails if the certificate is not issued at once and the response
		// does not repeat the URL of the order, so look at the order itself
		if o, waitErr := client.WaitOrder(ctx, orderURL); waitErr == nil && o.Status == acme.StatusValid {
			chain, err = client.FetchCert(ctx, o.CertURL, true)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("issue certificate: %w", err)
	}

	data, err := encodeKey(key)
	if err != nil {
		return nil, err
	}
	for _, der := range chain {
		data = append(data, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}
	c, err := m.parse(data)
	if err != nil {
		return nil, err
	}
	if err := writeFile(m.certFile(), data); err != nil {
		// Still usable until the next restart
		slog.Error("Failed to save certificate", slog.String("error", err.Error()))
	}
	return c, nil
}

func (m *Manager) authorize(ctx context.Context, client *acme.Client, url string) error {
	authz, err := client.GetAuthorization(ctx, url)
	if err != nil {
		return err
	}
	if authz.Status == acme.StatusValid {
		return nil // from an earlier attempt
	}
	var challenge *acme.Challenge
	for _, c := range authz.Challenges {
		if c.Type == "dns-01" {
			challenge = c
		}
	}
	if challenge == nil {
		return errors.New("the certificate authority does not offer the DNS challenge")
	}
	value, err := client.DNS01ChallengeRecord(challenge.Token)
	if err != nil {
		return err
	}

	remove, err := m.dns.addTXT(ctx, "_acme-challenge."+m.domain, value)
	if err != nil {
		return err
	}
	defer func() {
		// Also when ctx has expired
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := remove(cleanupCtx); err != nil {
			slog.Warn("Failed to remove temporary DNS record", slog.String("error", err.Error()))
		}
	}()

	// The record is not looked up here, as DNS of the local network is likely to
	// answer for this domain by itself
	select {
	case <-time.After(m.propagationDelay):
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, err := client.Accept(ctx, challenge); err != nil {
		return err
	}
	_, err = client.WaitAuthorization(ctx, authz.URI)
	return err
}

// accountKey identifies this installation to the certificate authority
func (m *Manager) accountKey() (crypto.Signer, error) {
	file := filepath.Join(m.dir, "account.pem")
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		if data, err = encodeKey(key); err != nil {
			return nil, err
		}
		return key, writeFile(file, data)
	}
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("no key in %s", file)
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

func encodeKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), nil
}

// writeFile replaces a file at once, readable only by its owner
func writeFile(name string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), name)
}
