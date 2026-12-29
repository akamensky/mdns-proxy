#!/bin/bash
# Tests the Docker image with real containers, using Avahi as the client.
# Meant for a disposable machine such as a CI runner: it changes the network
# and Avahi configuration. Usage: test/e2e.sh IMAGE
set -euo pipefail

IMAGE="$1"
IFACE="$(ip -4 route show default | awk '{print $5; exit}')"
IPV4="$(ip -4 -o addr show dev "$IFACE" | awk '{sub("/.*", "", $4); print $4; exit}')"
FAILED=0

# check DESCRIPTION EXPECTED COMMAND...
# Passes once the command prints exactly EXPECTED, retrying for up to TRIES seconds
TRIES=15
check() {
  local description="$1" expected="$2" actual=""
  shift 2
  for _ in $(seq "$TRIES"); do
    actual="$("$@" 2>/dev/null || true)"
    if [ "$actual" = "$expected" ]; then
      echo "PASS: $description"
      return
    fi
    sleep 1
  done
  echo "FAIL: $description: expected '$expected', got '$actual'"
  FAILED=1
}

mdns4() { timeout 8 avahi-resolve -4 -n "$1" | awk '{print $2}'; }
mdns6() { timeout 8 avahi-resolve -6 -n "$1" | awk '{print $2}'; }
# dns NAME TYPE [SERVER [PORT]]
dns() { dig +short +time=3 +tries=1 -p "${4:-53}" "@${3:-$IPV4}" "$1" "$2" +notcp | sort | paste -sd " "; }
dns_status() { dig +time=3 +tries=1 "@$IPV4" "$1" "${2:-A}" | sed -n 's/.*status: \([A-Z]*\).*/\1/p'; }
# The backend prints the headers it got. get NAME ADDRESS HEADER
get() { curl -s -m 5 --resolve "$1:80:$2" "http://$1/" | tr -d '\r' | sed -n "s/^$3: //p"; }
status() { curl -s -m 5 -o /dev/null -w '%{http_code}' --resolve "$1:80:$2" "http://$1/"; }

docker_address() { ip -4 -o addr show | awk '{sub("/.*", "", $4); print $4}' | grep -xF "$(docker network inspect -f "{{(index .IPAM.Config 0).Gateway}}" "$1")"; }
resolved_uses_port() { sudo ss -lunpH "sport = :53" | grep -q systemd-resolve && echo yes; }
# listens ADDRESS: whether port 53 is open on it
listens() { sudo ss -lunH "sport = :53" | awk '{print $4}' | grep -qxF "$1:53" && echo yes || echo no; }
proxy_state() { docker inspect -f "{{.State.Status}} {{.State.ExitCode}}" mdns-proxy; }
logged() { docker logs mdns-proxy 2>&1 | grep -c "$1"; }

DOCKER_ARGS=()
start_proxy() {
  docker rm -f mdns-proxy >/dev/null 2>&1 || true
  docker run -d --name mdns-proxy --network host -v /var/run/docker.sock:/var/run/docker.sock:ro \
    "${DOCKER_ARGS[@]}" "$IMAGE" "$@" >/dev/null
}
start_app() {
  docker run -d --name "$1" -p "127.0.0.1:$2:80" --label mdns-proxy.enable=true --label "mdns-proxy.name=$1" \
    --label "mdns-proxy.address=http://127.0.0.1:$2" traefik/whoami >/dev/null
}

trap 'echo "--- mdns-proxy log"; docker logs mdns-proxy 2>&1 | tail -50' EXIT

# Only look at the main interface, as names are also published on Docker bridges
sudo sed -i "s/^#\?allow-interfaces=.*/allow-interfaces=$IFACE/; s/^#\?use-ipv6=.*/use-ipv6=yes/" /etc/avahi/avahi-daemon.conf
sudo systemctl restart avahi-daemon
sudo ip -6 addr add fd00::5/64 dev "$IFACE" nodad

start_app one 9001
start_proxy -dnsSuffix=home.example.com

echo "=== mDNS"
check "IPv4 address" "$IPV4" mdns4 one.local
check "IPv6 address" "fd00::5" mdns6 one.local
check "unknown name" "" mdns4 nope.local

echo "=== Proxy"
check "IPv4 client address" "$IPV4" get one.local "$IPV4" X-Real-Ip
check "IPv6 client address" "fd00::5" get one.local "[fd00::5]" X-Real-Ip
check "forwarded host" "one.local" get one.local "[fd00::5]" X-Forwarded-Host
check "unknown name" "404" status nope.local "[fd00::5]"

echo "=== DNS"
check "systemd-resolved is using port 53" "yes" resolved_uses_port
check "asked over IPv6" "$IPV4" dns one.home.example.com A fd00::5
check "listens on the main address" "yes" listens "$IPV4"
check "default Docker network exists" "172.17.0.1" docker_address bridge
check "does not listen on it" "no" listens 172.17.0.1
docker network create test-network >/dev/null
sleep 11 # two checks for new addresses
check "does not listen on a new Docker network" "no" listens "$(docker_address test-network)"
check "IPv4 address" "$IPV4" dns one.home.example.com A
check "IPv6 address" "fd00::5" dns one.home.example.com AAAA
check "all addresses" "$(echo "$IPV4 fd00::5" | tr " " "\n" | sort | paste -sd " ")" dns one.home.example.com ANY
check "existing name" "NOERROR" dns_status one.home.example.com
check "unknown name" "NXDOMAIN" dns_status nope.home.example.com
check "unknown name, IPv6" "NXDOMAIN" dns_status nope.home.example.com AAAA
check "other domain" "REFUSED" dns_status example.org
check "proxy accepts the name" "200" status one.home.example.com "$IPV4"

echo "=== Services changing while running"
start_app two 9002
check "added service resolves" "$IPV4" mdns4 two.local
check "added service is proxied" "200" status two.local "[fd00::5]"
check "first service still resolves" "$IPV4" mdns4 one.local
docker rm -f two >/dev/null
check "removed service is forgotten" "" mdns4 two.local
check "removed service is not proxied" "404" status two.local "$IPV4"

echo "=== Addresses changing while running"
sudo ip -6 addr del fd00::5/64 dev "$IFACE"
check "removed IPv6 address is forgotten" "" mdns6 one.local
check "IPv4 address stays" "$IPV4" mdns4 one.local
sudo ip -6 addr add fd00::6/64 dev "$IFACE" nodad
check "new IPv6 address is published" "fd00::6" mdns6 one.local
check "new IPv6 address is proxied" "200" status one.local "[fd00::6]"
check "new IPv6 address answers DNS" "$IPV4" dns one.home.example.com A fd00::6

echo "=== Listening on IPv4 only"
start_proxy -listenAddr=0.0.0.0:80 -dnsSuffix=home.example.com "-dnsListenAddr=$IPV4:53"
sudo systemctl restart avahi-daemon # drop its cache
check "IPv4 address" "$IPV4" mdns4 one.local
check "IPv6 address is not published" "" mdns6 one.local
check "IPv4 address in DNS" "$IPV4" dns one.home.example.com A
check "name still exists for IPv6 queries" "NOERROR" dns_status one.home.example.com AAAA
check "no IPv6 address in DNS" "" dns one.home.example.com AAAA

echo "=== DNS on one socket for all addresses"
# Not on port 53, as systemd-resolved is using it. The second IPv6 address
# makes sure that answers come from the address which was asked.
sudo ip -6 addr add fd00::7/64 dev "$IFACE" nodad
start_proxy -dnsSuffix=home.example.com -dnsListenAddr=:5300
check "over IPv4" "$IPV4" dns one.home.example.com A "$IPV4" 5300
check "over IPv4 loopback" "$IPV4" dns one.home.example.com A 127.0.0.1 5300
check "over IPv6" "$IPV4" dns one.home.example.com A fd00::6 5300
check "over the second IPv6 address" "$IPV4" dns one.home.example.com A fd00::7 5300
check "both IPv6 addresses" "fd00::6 fd00::7" dns one.home.example.com AAAA fd00::6 5300

echo "=== DNS on chosen addresses"
start_proxy -dnsSuffix=home.example.com "-dnsListenAddr=$IPV4:5300" "-dnsListenAddr=[fd00::6]:5300" -dnsListenAddr=127.0.0.53:53
check "first address" "$IPV4" dns one.home.example.com A "$IPV4" 5300
check "second address" "$IPV4" dns one.home.example.com A fd00::6 5300
check "address in use is logged once" "1" logged "127.0.0.53:53: bind: address already in use"
sleep 11 # two more attempts
check "address in use is still logged once" "1" logged "127.0.0.53:53: bind: address already in use"
check "keeps running" "running 0" proxy_state

echo "=== DNS without any usable address"
start_proxy -dnsSuffix=home.example.com -dnsListenAddr=127.0.0.53:53
check "fails to start" "exited 1" proxy_state

echo "=== HTTPS"
# Pebble is a certificate authority for tests by Let's Encrypt. It looks up DNS
# records in challtestsrv, where the stand-in for the Cloudflare API puts them.
WORK="$(mktemp -d)"
docker run -d --name challtestsrv --network host ghcr.io/letsencrypt/pebble-challtestsrv:latest \
  -defaultIPv6 "" -dnsserver 127.0.0.1:8053 -http01 "" -https01 "" -tlsalpn01 "" -doh "" >/dev/null
docker run -d --name pebble --network host -e PEBBLE_VA_NOSLEEP=1 ghcr.io/letsencrypt/pebble:latest \
  -config test/config/pebble-config.json -strict -dnsserver 127.0.0.1:8053 >/dev/null
curl -sSf -o "$WORK/pebble.pem" https://raw.githubusercontent.com/letsencrypt/pebble/main/test/certs/pebble.minica.pem
python3 "$(dirname "$0")/cloudflare.py" >"$WORK/cloudflare.log" 2>&1 &
trap 'echo "--- mdns-proxy log"; docker logs mdns-proxy 2>&1 | tail -50; cat "$WORK/cloudflare.log"; kill %1' EXIT

root_certificate() { curl -skf -m 5 https://127.0.0.1:15000/roots/0 | tee "$WORK/root.pem" | head -1; }
https() { curl -s -m 5 --cacert "$WORK/root.pem" --resolve "$1:443:$2" "https://$1/"; }
https_header() { https "$1" "$2" | tr -d '\r' | sed -n "s/^$3: //p"; }
redirect() { curl -s -m 5 -o /dev/null -w '%{http_code} %{redirect_url}' --resolve "$1:80:$IPV4" "http://$1$2"; }
certificate() { echo | openssl s_client -connect "$IPV4:443" -servername one.home.example.com 2>/dev/null | openssl x509 -noout "$@"; }
certificate_names() { certificate -ext subjectAltName | tail -1 | tr -d ' '; }
records() { curl -s http://127.0.0.1:8060/count; }

TLS_ARGS=(-dnsSuffix=home.example.com -acmeDirectory=https://localhost:14000/dir)
check "certificate authority is ready" "-----BEGIN CERTIFICATE-----" root_certificate
DOCKER_ARGS=(-e CLOUDFLARE_API_TOKEN=secret -e CLOUDFLARE_API_URL=http://127.0.0.1:8060/client/v4
  -e SSL_CERT_FILE=/pebble.pem -v "$WORK/pebble.pem:/pebble.pem:ro" -v mdns-proxy-data:/data)
start_proxy "${TLS_ARGS[@]}"
check "HTTP works while there is no certificate" "200 " redirect one.home.example.com /
TRIES=90 check "trusted certificate" "https" https_header one.home.example.com "$IPV4" X-Forwarded-Proto
check "over IPv6" "fd00::6" https_header one.home.example.com "[fd00::6]" X-Real-Ip
check "wildcard certificate" "DNS:*.home.example.com" certificate_names
check "temporary records were created" "1 0" records
check "HTTP redirects to HTTPS" "307 https://one.home.example.com/a?b=c" redirect one.home.example.com "/a?b=c"
check "names under .local do not redirect" "200 " redirect one.local /
check "unknown names do not redirect" "404 " redirect nope.home.example.com /
check "files are private" "600" docker exec mdns-proxy stat -c %a /data/home.example.com.pem

SERIAL="$(certificate -serial)"
start_proxy "${TLS_ARGS[@]}"
check "new container keeps the certificate" "$SERIAL" certificate -serial
check "no new certificate was requested" "1 0" records

docker rm -f mdns-proxy >/dev/null
sudo python3 -m http.server 443 >/dev/null 2>&1 &
sleep 2
start_proxy "${TLS_ARGS[@]}"
sleep 5
check "HTTP works while port 443 is in use" "200 " redirect one.home.example.com /
sudo pkill -f "http.server 443"
check "HTTPS starts once port 443 is free" "$SERIAL" certificate -serial

exit "$FAILED"
