package dns

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"sync"
	"time"
)

const (
	defaultPort     = "53"
	refreshInterval = 5 * time.Second // how often addresses are checked for changes
)

type server struct {
	listenAddrs []string // all addresses of the host if empty
	dnsSuffix   string
	localSuffix string

	lock      sync.Mutex
	listeners map[string]*conn  // by listen address
	failed    map[string]string // last error by listen address, to log it only once
}

// Serve answers queries for names directly under dnsSuffix by resolving them
// under localSuffix. It listens on each of listenAddrs or, if there are none, on
// each address of the host except loopback. Unlike a single socket for all
// addresses, this works when another DNS server uses some of them, which is what
// systemd-resolved does on loopback.
//
// Addresses which cannot be used are logged and tried again later. Serve only
// returns if none of them can be used at start.
func Serve(listenAddrs []string, dnsSuffix, localSuffix string) error {
	s := &server{
		listenAddrs: listenAddrs,
		dnsSuffix:   dnsSuffix,
		localSuffix: localSuffix,
		listeners:   make(map[string]*conn),
		failed:      make(map[string]string),
	}
	if err := s.refresh(); len(s.listeners) == 0 {
		return fmt.Errorf("failed to start DNS server: no address to listen on: %w", err)
	}
	for range time.Tick(refreshInterval) {
		s.refresh()
	}
	return nil
}

// refresh starts listening on addresses which are not in use yet, and stops
// doing so on those the host no longer has. It returns the errors of all
// addresses which cannot be used.
func (s *server) refresh() error {
	s.lock.Lock()
	defer s.lock.Unlock()

	wanted := s.listenAddrs
	if len(wanted) == 0 {
		var err error
		if wanted, err = hostAddrs(); err != nil {
			slog.Error("Failed to list network addresses", slog.String("error", err.Error()))
			return err
		}
	}

	for addr, c := range s.listeners {
		if !slices.Contains(wanted, addr) {
			slog.Info(fmt.Sprintf("Stopped answering DNS on %s", addr))
			c.close()
			delete(s.listeners, addr)
		}
	}
	for addr := range s.failed {
		if !slices.Contains(wanted, addr) {
			delete(s.failed, addr)
		}
	}

	var errs []error
	for _, addr := range wanted {
		if s.listeners[addr] != nil {
			continue
		}
		c, err := listen(addr)
		if err != nil {
			errs = append(errs, err)
			if s.failed[addr] != err.Error() {
				s.failed[addr] = err.Error()
				slog.Error("Failed to answer DNS on an address, will keep trying", slog.String("error", err.Error()))
			}
			continue
		}
		delete(s.failed, addr)
		s.listeners[addr] = c
		slog.Info(fmt.Sprintf("Answering DNS for *.%s on %s", s.dnsSuffix, addr))
		go s.serve(addr, c)
	}
	return errors.Join(errs...)
}

func (s *server) serve(addr string, c *conn) {
	buf := make([]byte, maxPacketSize)
	for {
		n, client, local, err := c.read(buf)
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			slog.Error("Failed to read DNS query", slog.String("address", addr), slog.String("error", err.Error()))
			// Have it opened again
			s.lock.Lock()
			defer s.lock.Unlock()
			c.close()
			if s.listeners[addr] == c {
				delete(s.listeners, addr)
			}
			return
		}
		query := slices.Clone(buf[:n])
		go func() {
			resp, err := respond(query, s.dnsSuffix, s.localSuffix, lookupMDNS)
			if err != nil {
				return // not a DNS query, nothing to answer
			}
			if err := c.write(resp, client, local); err != nil && !errors.Is(err, net.ErrClosed) {
				slog.Error("Failed to send DNS response", slog.String("error", err.Error()))
			}
		}()
	}
}

// hostAddrs returns the listen addresses for all addresses of the host, except
// loopback and link-local IPv6 ones
func hostAddrs() ([]string, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	var result []string
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || ipNet.IP.IsLoopback() || (ipNet.IP.To4() == nil && ipNet.IP.IsLinkLocalUnicast()) {
			continue
		}
		result = append(result, net.JoinHostPort(ipNet.IP.String(), defaultPort))
	}
	return result, nil
}
