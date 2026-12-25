"""Stands in for api.github.com and offers the files of a folder as Gitika's newest release.
usage: releases.py <version> <folder> <certificate and key>"""

import json
import ssl
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

version, folder, certificate = sys.argv[1], Path(sys.argv[2]), sys.argv[3]


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        file = folder / Path(self.path).name
        if self.path == "/repos/pantafive/gitika/releases/latest":
            assets = [{"name": f.name, "size": f.stat().st_size, "url": f"https://api.github.com/{f.name}"} for f in folder.iterdir()]
            body = json.dumps({"tag_name": f"v{version}", "assets": assets}).encode()
        elif file.is_file():
            body = file.read_bytes()
        else:
            return self.send_error(404)
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


server = ThreadingHTTPServer(("127.0.0.1", 443), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(certificate)
server.socket = context.wrap_socket(server.socket, server_side=True)
server.serve_forever()
