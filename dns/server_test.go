package dns

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
)

func TestRefresh(t *testing.T) {
	taken, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	takenAddr := taken.LocalAddr().String()

	s := &server{
		listenAddrs: []string{takenAddr, "127.0.0.1:0"},
		listeners:   make(map[string]*conn),
		failed:      make(map[string]string),
	}
	if err := s.refresh(); err == nil || len(s.listeners) != 1 || len(s.failed) != 1 {
		t.Errorf("one address taken: got %d listeners, error %v", len(s.listeners), err)
	}

	taken.Close()
	if err := s.refresh(); err != nil || len(s.listeners) != 2 || len(s.failed) != 0 {
		t.Errorf("address free again: got %d listeners, error %v", len(s.listeners), err)
	}

	s.listenAddrs = []string{takenAddr}
	if err := s.refresh(); err != nil || len(s.listeners) != 1 {
		t.Errorf("address gone: got %d listeners, error %v", len(s.listeners), err)
	}
	s.listeners[takenAddr].close()
}

func TestServeFailsWithoutAddress(t *testing.T) {
	taken, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	if err := Serve([]string{taken.LocalAddr().String()}, "home.example.com", "local", nil); err == nil {
		t.Error("expected an error")
	}
}

func TestHostAddrsExcluded(t *testing.T) {
	s := &server{excluded: func() ([]netip.Prefix, error) { return nil, nil }}
	all, err := s.hostAddrs()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Skip("no usable address")
	}
	first := netip.MustParseAddrPort(all[0]).Addr()

	s.excluded = func() ([]netip.Prefix, error) {
		return []netip.Prefix{netip.PrefixFrom(first, first.BitLen())}, nil
	}
	if got, _ := s.hostAddrs(); !slices.Equal(got, all[1:]) {
		t.Errorf("got %v, want %v", got, all[1:])
	}

	// The last known subnets stay excluded if listing them fails
	s.excluded = func() ([]netip.Prefix, error) { return nil, errors.New("failed") }
	if got, _ := s.hostAddrs(); !slices.Equal(got, all[1:]) {
		t.Errorf("after an error: got %v, want %v", got, all[1:])
	}
}
