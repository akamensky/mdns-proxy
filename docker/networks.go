package docker

import (
	"context"
	"net/netip"

	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
)

// BridgeSubnets returns the subnets of Docker's own bridge networks. Networks of
// other types, such as macvlan, are left out as they can share the subnet of the
// local network.
func BridgeSubnets() ([]netip.Prefix, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	defer cli.Close()

	networks, err := cli.NetworkList(context.Background(), network.ListOptions{})
	if err != nil {
		return nil, err
	}

	var result []netip.Prefix
	for _, n := range networks {
		if n.Driver != "bridge" {
			continue
		}
		for _, c := range n.IPAM.Config {
			if subnet, err := netip.ParsePrefix(c.Subnet); err == nil {
				result = append(result, subnet)
			}
		}
	}
	return result, nil
}
