// Package mdns answers mDNS (RFC 6762) queries for the addresses of a set of
// host names, which can be changed at any time.
//
// It only covers what publishing host names needs. There is no service
// discovery (DNS-SD), no probing for name conflicts and no suppression of
// answers already known to the client.
package mdns

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

const (
	refreshInterval  = 5 * time.Second // how often interfaces are checked for changes
	announceInterval = time.Second     // between the two announcements of a change
	maxPacketSize    = 9000
)

var (
	lock       sync.Mutex
	names      []string // fully qualified, lower case
	interfaces = make(map[int]*iface)
	transports []*transport
	serveIPv6  bool
)

// iface is a network interface on which names are published
type iface struct {
	net.Interface
	prefixes []netip.Prefix        // all addresses with their networks
	joined   map[*transport]bool   // multicast groups joined
	warned   map[*transport]string // last join error, to log it only once
}

// addrs returns the addresses to publish. Link-local IPv6 addresses are left
// out, as they are not usable without knowing the interface.
func (i *iface) addrs() []netip.Addr {
	var result []netip.Addr
	for _, p := range i.prefixes {
		if a := p.Addr(); a.Is4() || (serveIPv6 && !a.IsLinkLocalUnicast()) {
			result = append(result, a)
		}
	}
	return result
}

// Start begins answering queries. IPv6 addresses are published only if
// withIPv6 is set, i.e. if there is something listening on them.
func Start(withIPv6 bool) error {
	lock.Lock()
	defer lock.Unlock()

	serveIPv6 = withIPv6

	var errs []error
	for _, listen := range []func() (*transport, error){listenIPv4, listenIPv6} {
		t, err := listen()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		transports = append(transports, t)
	}
	if len(transports) == 0 {
		return fmt.Errorf("failed to start mDNS server: %w", errors.Join(errs...))
	}
	for _, err := range errs {
		slog.Warn("mDNS is only available on one IP version", slog.String("error", err.Error()))
	}

	if err := refresh(); err != nil {
		return fmt.Errorf("failed to start mDNS server: %w", err)
	}
	for _, t := range transports {
		go serve(t)
	}
	go func() {
		for range time.Tick(refreshInterval) {
			lock.Lock()
			if err := refresh(); err != nil {
				slog.Error("Failed to list network interfaces", slog.String("error", err.Error()))
			}
			lock.Unlock()
		}
	}()
	return nil
}

// Set replaces the published names. New names are announced, and clients are
// told to forget the removed ones.
func Set(nameset []string) {
	lock.Lock()
	defer lock.Unlock()

	newNames := make([]string, 0, len(nameset))
	for _, name := range nameset {
		newNames = append(newNames, strings.ToLower(name)+".")
	}
	var added, removed []string
	for _, name := range newNames {
		if !slices.Contains(names, name) {
			added = append(added, name)
		}
	}
	for _, name := range names {
		if !slices.Contains(newNames, name) {
			removed = append(removed, name)
		}
	}
	names = newNames

	for _, i := range interfaces {
		for _, name := range removed {
			multicast(i, goodbye(name, i.addrs()))
		}
	}
	announce(added, nil)

	slog.Info(fmt.Sprintf("Set %v", nameset))
}

// announce sends the records of nameset twice, as single packets may get lost.
// It does so on the interface with the given index, or on all of them if nil.
// The lock must be held.
func announce(nameset []string, index *int) {
	if len(nameset) == 0 {
		return
	}
	send := func() {
		for _, i := range interfaces {
			if index != nil && i.Index != *index {
				continue
			}
			for _, name := range nameset {
				// May have been removed since the first announcement
				if slices.Contains(names, name) {
					multicast(i, announcement(name, i.addrs()))
				}
			}
		}
	}
	send()
	time.AfterFunc(announceInterval, func() {
		lock.Lock()
		defer lock.Unlock()
		send()
	})
}

// refresh starts using new interfaces and announces changed addresses.
// The lock must be held.
func refresh() error {
	list, err := net.Interfaces()
	if err != nil {
		return err
	}

	seen := make(map[int]bool)
	for _, ifc := range list {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagMulticast == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		current := &iface{Interface: ifc, joined: make(map[*transport]bool), warned: make(map[*transport]string)}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue // it is gone already
		}
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				current.prefixes = append(current.prefixes, p)
			}
		}
		if len(current.addrs()) == 0 {
			continue // nothing to publish, e.g. the host side of a container's veth
		}
		seen[ifc.Index] = true

		var before []netip.Addr
		if known, ok := interfaces[ifc.Index]; ok {
			before = known.addrs()
			current.joined, current.warned = known.joined, known.warned
		}
		interfaces[ifc.Index] = current

		for _, t := range transports {
			if current.joined[t] || !slices.ContainsFunc(current.prefixes, func(p netip.Prefix) bool { return p.Addr().Is4() == t.ipv4 }) {
				continue
			}
			if err := t.join(&ifc); err != nil {
				if current.warned[t] != err.Error() {
					current.warned[t] = err.Error()
					slog.Warn("Failed to join mDNS group", slog.String("interface", ifc.Name), slog.String("error", err.Error()))
				}
				continue
			}
			current.joined[t] = true
		}

		if !slices.Equal(before, current.addrs()) {
			// Announcing only replaces addresses of the same type, so lost ones
			// have to be withdrawn in case none of that type is left
			lost := slices.DeleteFunc(before, func(a netip.Addr) bool { return slices.Contains(current.addrs(), a) })
			if len(lost) > 0 {
				for _, name := range names {
					multicast(current, goodbye(name, lost))
				}
			}
			announce(names, &ifc.Index)
		}
	}

	for index := range interfaces {
		if !seen[index] {
			delete(interfaces, index)
		}
	}
	return nil
}

// multicast sends a message to everyone on the interface
func multicast(i *iface, msg *dnsmessage.Message) {
	for _, t := range transports {
		if i.joined[t] {
			send(t, i, msg, t.group)
		}
	}
}

func send(t *transport, i *iface, msg *dnsmessage.Message, dst *net.UDPAddr) {
	packet, err := msg.Pack()
	if err == nil {
		err = t.write(packet, i.Index, dst)
	}
	if err != nil {
		slog.Debug("Failed to send mDNS packet", slog.String("interface", i.Name), slog.String("error", err.Error()))
	}
}

func serve(t *transport) {
	buf := make([]byte, maxPacketSize)
	for {
		p, err := t.read(buf)
		if err != nil {
			slog.Error("Failed to read mDNS packet", slog.String("error", err.Error()))
			time.Sleep(time.Second)
			continue
		}
		handle(t, p)
	}
}

func handle(t *transport, p packet) {
	lock.Lock()
	defer lock.Unlock()

	i, ok := interfaces[p.ifIndex]
	if !ok {
		return
	}
	// Queries sent directly to this host are only accepted from its own network
	if !p.dst.IsMulticast() && !onLink(p.src, i.prefixes) {
		return
	}

	legacy := p.src.Port != t.group.Port
	for _, r := range respond(p.data, names, i.addrs(), legacy) {
		if r.unicast {
			send(t, i, r.msg, p.src)
		} else {
			send(t, i, r.msg, t.group)
		}
	}
}

func onLink(src *net.UDPAddr, prefixes []netip.Prefix) bool {
	addr := src.AddrPort().Addr().Unmap().WithZone("")
	return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(addr) })
}
