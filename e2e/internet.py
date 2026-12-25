"""Stands in for api.github.com, where it offers the files of a folder as Gitika's newest release, and for gitlab.com, where
jane-doe allows every sign-in at once.
usage: internet.py <version> <folder> <certificate and key>"""

import base64
import hashlib
import json
import ssl
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlencode, urlsplit

version, folder, certificate = sys.argv[1], Path(sys.argv[2]), sys.argv[3]
sign_in = {}


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        url = urlsplit(self.path)
        file = folder / Path(url.path).name
        if url.path == "/repos/pantafive/gitika/releases/latest":
            assets = [{"name": f.name, "size": f.stat().st_size, "url": f"https://api.github.com/{f.name}"} for f in folder.iterdir()]
            self.reply(json.dumps({"tag_name": f"v{version}", "assets": assets}))
        elif file.is_file():
            self.reply(file.read_bytes())
        elif url.path == "/oauth/authorize":
            sign_in.update({name: values[0] for name, values in parse_qs(url.query).items()})
            self.send_response(302)
            self.send_header("Location", sign_in["redirect_uri"] + "?" + urlencode({"code": "e2e", "state": sign_in["state"]}))
            self.end_headers()
        elif url.path == "/api/v4/user":
            self.reply(json.dumps({"id": 1, "username": "jane-doe"}))
        elif url.path.startswith("/api/v4/"):
            self.reply("[]")
        else:
            self.send_error(404)

    def do_POST(self):
        form = parse_qs(self.rfile.read(int(self.headers["Content-Length"])).decode())
        verifier = form.get("code_verifier", [""])[0]
        challenge = base64.urlsafe_b64encode(hashlib.sha256(verifier.encode()).digest()).rstrip(b"=").decode()
        if self.path != "/oauth/token" or challenge != sign_in.get("code_challenge"):
            return self.send_error(400)
        self.reply(json.dumps({"access_token": "e2e", "refresh_token": "e2e", "expires_in": 7200}))

    def reply(self, body):
        body = body.encode() if isinstance(body, str) else body
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


server = ThreadingHTTPServer(("127.0.0.1", 443), Handler)
context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
context.load_cert_chain(certificate)
server.socket = context.wrap_socket(server.socket, server_side=True)
server.serve_forever()
