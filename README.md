# mDNS-Proxy service

## Overview

A service that discovers applications running on Docker, then publishes their name as another hostname on mDNS and sets up a reverse proxy. 
This is a simple enough solution for many home labs that allow forgetting about different ports.

It currently has some limitations:

- Since mDNS is a multicast, if it is running in the container then it should be using the host network (any other solution is overcomplicating it IMO).
- Since it discovers applications on Docker, it needs docker Unix socket accessible to it, so it needs to be either mounted in container, or be running as root as a user who is a member of docker group.
- Names are published with all IPv4 and IPv6 addresses of the host, except link-local IPv6 ones. IPv6 addresses are usually public, so make sure that the router blocks incoming IPv6 connections, or use `-listenAddr=0.0.0.0:80` to only use IPv4

## Install

### With Docker

In your compose file add a service as such:

```yaml
  mdns-proxy:
    image: "ghcr.io/akamensky/mdns-proxy:latest"
    container_name: "mdns-proxy"
    network_mode: "host"
    ports:
      - "80:80"
    volumes:
      - "/var/run/docker.sock:/var/run/docker.sock:ro"
```

### Without Docker

You will need Go 1.23 or newer

1. `git clone https://github.com/akamensky/mdns-proxy.git`
2. `cd mdns-proxy`
3. `go build .`
4. Use produced binary

## Usage

For each application that you want to be accessible on local network via mDNS add following labels in compose (or similar via CLI):

```yaml
    labels:
      - "mdns-proxy.enable=true"
      - "mdns-proxy.name=servicename"
      - "mdns-proxy.address=https://127.0.0.1:8999"
```

- This assumes that the application is exposed to 127.0.0.1 only and 8999 is the port it exposes on the host machine
- With that the service will be available over mDNS as `servicename.local` and it will be proxied according to that name

## Configuration

```
$ ./mdns-proxy -h
  -listenAddr string
        Specify the address to listen on, IPv4 and IPv6 if no host is given (default ":80")
  -localSuffix string
        Specify the local suffix used for mDNS network (default "local")
  -dnsSuffix string
        Also serve names under this regular DNS domain, e.g. home.example.com (disabled if empty)
  -dnsListenAddr address
        Specify the address for DNS server to listen on, only used with dnsSuffix. Can be repeated (default port 53 on each address of the host except loopback and Docker networks)
```

### Access without mDNS (e.g. over VPN)

mDNS does not leave the local network. With `-dnsSuffix` set, the service also runs a small DNS server which answers `servicename.home.example.com` with the addresses of `servicename.local`, and the proxy accepts both names:

```yaml
    command: ["-dnsSuffix=home.example.com"]
```

- Forward the domain to this server from the main DNS server (router)
- Names are looked up over mDNS, so services on other hosts of the same network are found too. Each host has to run with the same `-dnsSuffix` for its proxy to accept these names
- By default it listens on each address of the host except loopback and those of Docker bridge networks, so it can run next to `systemd-resolved`. To choose the addresses, repeat `-dnsListenAddr`, e.g. `-dnsListenAddr=10.0.0.10:53 -dnsListenAddr=[fd00::10]:53`
- Addresses which cannot be used are logged and tried again every 5 seconds. It only fails to start if none can be used
- Queries are accepted over IPv4 and IPv6 (UDP only). A, AAAA and ANY queries return the matching addresses

### HTTPS

With `-dnsSuffix` and a Cloudflare API token for that domain, the service gets a wildcard certificate (`*.home.example.com`) from Let's Encrypt, renews it, and serves HTTPS:

```yaml
    environment:
      CLOUDFLARE_API_TOKEN: "..."
    volumes:
      - "/var/run/docker.sock:/var/run/docker.sock:ro"
      - "mdns-proxy:/data"
```

- The token needs the permissions `Zone:Read` and `DNS:Edit` for the zone. It is used for temporary records which prove control of the domain, nothing has to be reachable from the internet
- Keep `/data` in a volume. Let's Encrypt limits how many certificates it issues, so do not get a new one with every new container
- `http://servicename.home.example.com` redirects to HTTPS. Names under `.local` stay on HTTP, as there are no certificates for them
- Setting the token means that you agree to the terms of Let's Encrypt. Use `-acmeDirectory` for another certificate authority
- Other options: `-tlsListenAddr` (default `:443`) and `-dataDir` (default `/data`)

## License

See LICENSE file.
