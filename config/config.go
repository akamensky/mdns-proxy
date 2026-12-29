package config

import (
	"flag"
	"strings"
)

func init() {
	listenAddr := flag.String("listenAddr", ":80", "Specify the address to listen on, IPv4 and IPv6 if no host is given")
	localSuffix := flag.String("localSuffix", "local", "Specify the local suffix used for mDNS network")
	dnsSuffix := flag.String("dnsSuffix", "", "Also serve names under this regular DNS domain, e.g. home.example.com (disabled if empty)")
	flag.Var(&DNSListenAddrs, "dnsListenAddr", "Specify the `address` for DNS server to listen on, only used with dnsSuffix. Can be repeated (default port 53 on each address of the host except loopback and Docker networks)")

	flag.Parse()

	ListenAddr = *listenAddr
	LocalSuffix = *localSuffix
	DNSSuffix = strings.ToLower(strings.Trim(*dnsSuffix, "."))
}

var (
	ListenAddr     string
	LocalSuffix    string
	DNSSuffix      string
	DNSListenAddrs listFlag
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
