package main

import (
	"log/slog"
	"mdns-proxy/cert"
	"mdns-proxy/config"
	"mdns-proxy/dns"
	"mdns-proxy/docker"
	"mdns-proxy/mdns"
	"mdns-proxy/proxy"
	"mdns-proxy/service"
	"net"
	"net/netip"
	"os"
	"sort"
	"time"
)

var currentServices []service.Service

func main() {
	if err := mdns.Start(acceptsIPv6(config.ListenAddr)); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}

	if config.DNSSuffix != "" {
		go func() {
			err := dns.Serve(config.DNSListenAddrs, config.DNSSuffix, config.LocalSuffix, docker.BridgeSubnets)
			slog.Error(err.Error())
			os.Exit(1)
		}()
	}

	if config.CloudflareToken != "" && config.DNSSuffix != "" {
		manager := cert.New(config.DNSSuffix, config.DataDir, config.ACMEDirectory, config.CloudflareToken)
		go manager.Run(func() {
			go proxy.ServeTLS(config.TLSListenAddr, manager.GetCertificate)
		})
	}

	do()
	t := time.NewTicker(5 * time.Second)
	for range t.C {
		do()
	}
}

func do() {
	newServices, err := docker.Discover()
	if err != nil {
		slog.Error(err.Error())
		return
	}
	sort.Slice(newServices, func(i, j int) bool {
		return newServices[i].Name() < newServices[j].Name()
	})

	// compare service slices and if same skip as it is a noop
	if serviceSlicesEqual(newServices, currentServices) {
		return
	}

	currentServices = newServices

	newNames := make([]string, 0, len(newServices))
	newProxyRules := make(map[string]string)
	// Generate new names list by appending configured suffix to the name
	for _, svc := range newServices {
		name := svc.Name() + "." + config.LocalSuffix
		newNames = append(newNames, name)
		newProxyRules[name] = svc.Address()
		if config.DNSSuffix != "" {
			newProxyRules[svc.Name()+"."+config.DNSSuffix] = svc.Address()
		}
	}

	// Set new names in mDNS server
	mdns.Set(newNames)

	// Setup proxy rules
	if err := proxy.SetRules(newProxyRules); err != nil {
		slog.Error(err.Error())
	}
}

// acceptsIPv6 tells if a server listening on addr can be reached over IPv6
func acceptsIPv6(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is6()
}

func serviceSlicesEqual(a, b []service.Service) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name() != b[i].Name() {
			return false
		}
		if a[i].Address() != b[i].Address() {
			return false
		}
	}
	return true
}
