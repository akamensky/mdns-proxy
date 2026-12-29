package config

import (
	"flag"
	"strings"
)

func init() {
	listenAddr := flag.String("listenAddr", ":80", "Specify the address to listen on, IPv4 and IPv6 if no host is given")
	localSuffix := flag.String("localSuffix", "local", "Specify the local suffix used for mDNS network")
	dnsSuffix := flag.String("dnsSuffix", "", "Also serve names under this regular DNS domain, e.g. home.example.com (disabled if empty)")
	dnsListenAddr := flag.String("dnsListenAddr", ":53", "Specify the address for DNS server to listen on, IPv4 and IPv6 if no host is given, only used with dnsSuffix")

	flag.Parse()

	ListenAddr = *listenAddr
	LocalSuffix = *localSuffix
	DNSSuffix = strings.ToLower(strings.Trim(*dnsSuffix, "."))
	DNSListenAddr = *dnsListenAddr
}

var (
	ListenAddr    string
	LocalSuffix   string
	DNSSuffix     string
	DNSListenAddr string
)
