package dns

import (
	"net"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

// conn is a UDP socket which can answer from the address the query was sent to.
// Otherwise the system chooses one, and on hosts with several addresses clients
// would drop answers coming from an unexpected one.
type conn struct {
	read  func(buf []byte) (n int, client net.Addr, local net.IP, err error)
	write func(data []byte, client net.Addr, local net.IP) error
	close func() error
}

func listen(listenAddr string) (*conn, error) {
	addr, err := net.ResolveUDPAddr("udp", listenAddr)
	if err != nil {
		return nil, err
	}
	// Without a host this accepts both IPv4 and IPv6, if the system has IPv6
	c, err := net.ListenUDP("udp", addr)
	if err != nil {
		return nil, err
	}

	if c.LocalAddr().(*net.UDPAddr).IP.To4() != nil {
		pc := ipv4.NewPacketConn(c)
		if err := pc.SetControlMessage(ipv4.FlagDst, true); err != nil {
			c.Close()
			return nil, err
		}
		return &conn{
			read: func(buf []byte) (int, net.Addr, net.IP, error) {
				n, cm, client, err := pc.ReadFrom(buf)
				if err != nil || cm == nil {
					return n, client, nil, err
				}
				return n, client, cm.Dst, nil
			},
			write: func(data []byte, client net.Addr, local net.IP) error {
				_, err := pc.WriteTo(data, &ipv4.ControlMessage{Src: local}, client)
				return err
			},
			close: c.Close,
		}, nil
	}

	pc := ipv6.NewPacketConn(c)
	if err := pc.SetControlMessage(ipv6.FlagDst, true); err != nil {
		c.Close()
		return nil, err
	}
	return &conn{
		read: func(buf []byte) (int, net.Addr, net.IP, error) {
			n, cm, client, err := pc.ReadFrom(buf)
			if err != nil || cm == nil {
				return n, client, nil, err
			}
			return n, client, cm.Dst, nil
		},
		write: func(data []byte, client net.Addr, local net.IP) error {
			_, err := pc.WriteTo(data, &ipv6.ControlMessage{Src: local}, client)
			return err
		},
		close: c.Close,
	}, nil
}
