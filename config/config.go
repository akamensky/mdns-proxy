package config

import (
	"flag"
	"strings"
)

func init() {
	listenAddr := flag.String("listenAddr", "0.0.0.0:80", "Specify the address to listen on")
	localSuffix := flag.String("localSuffix", "local", "Specify the local suffix used for mDNS network")
	dnsSuffix := flag.String("dnsSuffix", "", "Also serve names under this regular DNS domain, e.g. home.example.com (disabled if empty)")
	dnsListenAddr := flag.String("dnsListenAddr", "0.0.0.0:53", "Specify the address for DNS server to listen on, only used with dnsSuffix")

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
