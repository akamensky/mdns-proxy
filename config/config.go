package config

import (
	"flag"
	"os"
	"strings"
)

func init() {
	listenAddr := flag.String("listenAddr", ":80", "Specify the address to listen on, IPv4 and IPv6 if no host is given")
	localSuffix := flag.String("localSuffix", "local", "Specify the local suffix used for mDNS network")
	dnsSuffix := flag.String("dnsSuffix", "", "Also serve names under this regular DNS domain, e.g. home.example.com (disabled if empty)")
	flag.Var(&DNSListenAddrs, "dnsListenAddr", "Specify the `address` for DNS server to listen on, only used with dnsSuffix. Can be repeated (default port 53 on each address of the host except loopback and Docker networks)")

	tlsListenAddr := flag.String("tlsListenAddr", ":443", "Specify the address to listen on for HTTPS, only used if CLOUDFLARE_API_TOKEN is set")
	dataDir := flag.String("dataDir", "/data", "Specify the directory to keep certificates in")
	acmeDirectory := flag.String("acmeDirectory", "https://acme-v02.api.letsencrypt.org/directory", "Specify the URL of the certificate authority")

	flag.Parse()

	ListenAddr = *listenAddr
	LocalSuffix = *localSuffix
	DNSSuffix = strings.ToLower(strings.Trim(*dnsSuffix, "."))
	TLSListenAddr = *tlsListenAddr
	DataDir = *dataDir
	ACMEDirectory = *acmeDirectory
	// Not a flag, as those are visible to everyone on the host
	CloudflareToken = os.Getenv("CLOUDFLARE_API_TOKEN")
}

var (
	ListenAddr      string
	LocalSuffix     string
	DNSSuffix       string
	DNSListenAddrs  listFlag
	TLSListenAddr   string
	DataDir         string
	ACMEDirectory   string
	CloudflareToken string
)

// listFlag is a flag which can be given several times
type listFlag []string

func (l *listFlag) String() string {
	return strings.Join(*l, ", ")
}

func (l *listFlag) Set(value string) error {
	*l = append(*l, value)
	return nil
}
