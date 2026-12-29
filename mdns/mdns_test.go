package mdns

import (
	"net"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// Asks the running server over the network, on each IP version available
func TestServer(t *testing.T) {
	if err := Start(true); err != nil {
		t.Skip(err)
	}
	Set([]string{"mdns-proxy-test.local"})

	query := pack(t, &dnsmessage.Message{
		Header:    dnsmessage.Header{ID: 42},
		Questions: []dnsmessage.Question{question("mdns-proxy-test.local.", dnsmessage.TypeALL, dnsmessage.ClassINET)},
	})

	for _, tr := range transports {
		network := map[bool]string{true: "udp4", false: "udp6"}[tr.ipv4]
		t.Run(network, func(t *testing.T) {
			lock.Lock()
			var indexes []int
			for index, i := range interfaces {
				if i.joined[tr] {
					indexes = append(indexes, index)
				}
			}
			lock.Unlock()
			if len(indexes) == 0 {
				t.Skip("no usable interface")
			}

			// Some interfaces may be without a link, so one answer is enough
			for _, index := range indexes {
				answers, err := ask(network, tr.group, index, query)
				if err == nil && answers != "[]" {
					t.Logf("interface %d answered with %s", index, answers)
					return
				}
				t.Logf("interface %d: %s %v", index, answers, err)
			}
			t.Error("no answer")
		})
	}
}

func ask(network string, group *net.UDPAddr, ifIndex int, query []byte) (string, error) {
	conn, err := net.ListenUDP(network, nil)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	if network == "udp4" {
		_, err = ipv4.NewPacketConn(conn).WriteTo(query, &ipv4.ControlMessage{IfIndex: ifIndex}, group)
	} else {
		_, err = ipv6.NewPacketConn(conn).WriteTo(query, &ipv6.ControlMessage{IfIndex: ifIndex}, group)
	}
	if err != nil {
		return "", err
	}

	buf := make([]byte, maxPacketSize)
	conn.SetReadDeadline(time.Now().Add(time.Second))
	n, _, err := conn.ReadFromUDP(buf)
	if err != nil {
		return "", err
	}
	var msg dnsmessage.Message
	if err := msg.Unpack(buf[:n]); err != nil {
		return "", err
	}
	return types(msg.Answers), nil
}
