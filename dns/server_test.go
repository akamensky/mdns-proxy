package dns

import (
	"net"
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
	if err := Serve([]string{taken.LocalAddr().String()}, "home.example.com", "local"); err == nil {
		t.Error("expected an error")
	}
}
