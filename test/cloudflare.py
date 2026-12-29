"""Stand-in for the Cloudflare API, which puts TXT records in pebble-challtestsrv"""
import json
import urllib.request
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlparse

records = {}
created = 0


def challtestsrv(action, body):
    urllib.request.urlopen("http://127.0.0.1:8055/" + action, json.dumps(body).encode())


class Handler(BaseHTTPRequestHandler):
    def reply(self, result, status=200):
        self.send_response(status)
        self.end_headers()
        self.wfile.write(json.dumps({"success": status == 200, "errors": [], "result": result}).encode())

    def do_GET(self):
        url = urlparse(self.path)
        if url.path == "/count":  # for the tests: records created and left
            self.send_response(200)
            self.end_headers()
            self.wfile.write(f"{created} {len(records)}".encode())
            return
        self.reply([{"id": "zone"}] if parse_qs(url.query)["name"] == ["example.com"] else [])

    def do_POST(self):
        global created
        record = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.headers["Authorization"] != "Bearer secret" or not self.path.endswith("/zones/zone/dns_records"):
            self.reply(None, 403)
            return
        created += 1
        records[str(created)] = record["name"] + "."
        challtestsrv("set-txt", {"host": record["name"] + ".", "value": record["content"]})
        self.reply({"id": str(created)})

    def do_DELETE(self):
        challtestsrv("clear-txt", {"host": records.pop(self.path.rsplit("/", 1)[1])})
        self.reply({})


HTTPServer(("127.0.0.1", 8060), Handler).serve_forever()
