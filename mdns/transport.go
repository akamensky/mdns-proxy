package mdns

import (
	"errors"
	"net"

	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

var errNoInterface = errors.New("packet without interface information")

// transport is a socket for mDNS over one of the IP versions
type transport struct {
	ipv4  bool
	group *net.UDPAddr
	join  func(ifc *net.Interface) error
	read  func(buf []byte) (packet, error)
	write func(data []byte, ifIndex int, dst *net.UDPAddr) error
}

type packet struct {
	data    []byte
	ifIndex int
	src     *net.UDPAddr
	dst     net.IP
}

// Go makes sockets for multicast addresses reusable, so the port can be shared
// with other mDNS software on the host, such as Avahi.

func listenIPv4() (*transport, error) {
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}
	conn, err := net.ListenUDP("udp4", group)
	if err != nil {
		return nil, err
	}
	pc := ipv4.NewPacketConn(conn)
	if err := errors.Join(
		pc.SetControlMessage(ipv4.FlagInterface|ipv4.FlagDst, true),
		pc.SetMulticastTTL(255),
		pc.SetTTL(255),
		pc.SetMulticastLoopback(true), // for clients on this host
	); err != nil {
		conn.Close()
		return nil, err
	}

	return &transport{
		ipv4:  true,
		group: group,
		join:  func(ifc *net.Interface) error { return pc.JoinGroup(ifc, group) },
		read: func(buf []byte) (packet, error) {
			n, cm, src, err := pc.ReadFrom(buf)
			if err != nil {
				return packet{}, err
			}
			if cm == nil {
				return packet{}, errNoInterface
			}
			return packet{buf[:n], cm.IfIndex, src.(*net.UDPAddr), cm.Dst}, nil
		},
		write: func(data []byte, ifIndex int, dst *net.UDPAddr) error {
			_, err := pc.WriteTo(data, &ipv4.ControlMessage{IfIndex: ifIndex}, dst)
			return err
		},
	}, nil
}

func listenIPv6() (*transport, error) {
	group := &net.UDPAddr{IP: net.ParseIP("ff02::fb"), Port: 5353}
	conn, err := net.ListenUDP("udp6", group)
	if err != nil {
		return nil, err
	}
	pc := ipv6.NewPacketConn(conn)
	if err := errors.Join(
		pc.SetControlMessage(ipv6.FlagInterface|ipv6.FlagDst, true),
		pc.SetMulticastHopLimit(255),
		pc.SetHopLimit(255),
		pc.SetMulticastLoopback(true),
	); err != nil {
		conn.Close()
		return nil, err
	}

	return &transport{
		group: group,
		join:  func(ifc *net.Interface) error { return pc.JoinGroup(ifc, group) },
		read: func(buf []byte) (packet, error) {
			n, cm, src, err := pc.ReadFrom(buf)
			if err != nil {
				return packet{}, err
			}
			if cm == nil {
				return packet{}, errNoInterface
			}
			return packet{buf[:n], cm.IfIndex, src.(*net.UDPAddr), cm.Dst}, nil
		},
		write: func(data []byte, ifIndex int, dst *net.UDPAddr) error {
			_, err := pc.WriteTo(data, &ipv6.ControlMessage{IfIndex: ifIndex}, dst)
			return err
		},
	}, nil
}
