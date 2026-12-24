"""A stand-in for the platform and the download server, for test/installer.sh.

Usage: python3 platform.py <directory with the downloads> <log file>
"""
import json
import pathlib
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

downloads, log = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
tokens = {"enr_first": "upm_first", "enr_second": "upm_second"}
valid_key = None
JOBS = [
    {"id": 1, "name": "ping", "url": "ping://127.0.0.1", "check_interval": 5, "timeout": 5, "http_method": "GET", "options": {}},
    {"id": 2, "name": "port", "url": "tcp://127.0.0.1:8900", "check_interval": 5, "timeout": 5, "http_method": "GET", "options": {}},
    {"id": 3, "name": "machine", "url": "machine://x", "check_interval": 5, "timeout": 5, "http_method": "GET", "options": {"disk": 100.1}},
]


class Handler(BaseHTTPRequestHandler):
    def reply(self, code, data):
        body = data if isinstance(data, bytes) else json.dumps(data).encode()
        self.send_response(code)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def signed_in(self):
        if self.headers.get("Authorization") == f"Bearer {valid_key}":
            return True
        self.reply(401, {"detail": "Invalid or revoked agent key."})

    def do_GET(self):
        file = downloads / self.path.rpartition("/")[2]
        if self.path.startswith("/download/") and file.is_file():
            self.reply(200, file.read_bytes())
        elif self.path == "/api/agent-runner/jobs/":
            if self.signed_in():
                self.reply(200, JOBS)
        else:
            self.reply(404, {})

    def do_POST(self):
        global valid_key
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if self.path == "/api/agent-runner/enroll/":
            key = tokens.pop(data["token"], None)
            if key is None:
                return self.reply(400, {"detail": "The token was already used or has expired."})
            valid_key = key
            self.reply(201, {"key": key, "agent": {"name": "test"}})
        elif self.signed_in():
            with log.open("a") as file:
                for entry in data if isinstance(data, list) else [data]:
                    file.write(json.dumps({"key": valid_key, **entry}) + "\n")
            self.reply(200, {})

    def log_message(self, *args):
        pass


ThreadingHTTPServer(("127.0.0.1", 8900), Handler).serve_forever()
