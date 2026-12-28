"""Exercise account email over a loopback TLS test relay and a fresh loopback OJ."""

import http.cookiejar
import json
import os
import queue
import re
import socketserver
import ssl
import sys
import threading
from email import policy
from email.parser import BytesParser
from urllib.error import HTTPError
from urllib.request import HTTPCookieProcessor, ProxyHandler, Request, build_opener


ORIGIN = "http://127.0.0.1:18805/api/"
MESSAGES = queue.Queue()


class RelayHandler(socketserver.StreamRequestHandler):
    def handle(self):
        self.wfile.write(b"220 localhost test relay\r\n")
        while command := self.rfile.readline():
            verb = command.split(maxsplit=1)[0].upper()
            if verb in (b"EHLO", b"HELO"):
                self.wfile.write(b"250-localhost\r\n250 8BITMIME\r\n")
            elif verb in (b"MAIL", b"RCPT"):
                self.wfile.write(b"250 OK\r\n")
            elif verb == b"DATA":
                self.wfile.write(b"354 End with a dot\r\n")
                body = []
                while (line := self.rfile.readline()) not in (b"", b".\r\n"):
                    body.append(line[1:] if line.startswith(b"..") else line)
                MESSAGES.put(BytesParser(policy=policy.default).parsebytes(b"".join(body)))
                self.wfile.write(b"250 Delivered\r\n")
            elif verb == b"QUIT":
                self.wfile.write(b"221 Bye\r\n")
                return
            else:
                self.wfile.write(b"502 Unsupported command\r\n")


class TestRelay(socketserver.TCPServer):
    allow_reuse_address = True

    def __init__(self, certificate, private_key):
        self.tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        self.tls.load_cert_chain(certificate, private_key)
        super().__init__(("127.0.0.1", 18826), RelayHandler)

    def get_request(self):
        conn, peer = super().get_request()
        conn.settimeout(10)
        try:
            return self.tls.wrap_socket(conn, server_side=True), peer
        except OSError:
            conn.close()
            raise


class Role:
    def __init__(self):
        self.http = build_opener(ProxyHandler({}), HTTPCookieProcessor(http.cookiejar.CookieJar()))

    def call(self, path, data=None, method=None, status=200):
        task = Request(
            ORIGIN + path,
            json.dumps(data).encode() if data is not None else None,
            {"Content-Type": "application/json", "X-OJ-Request": "1"},
            method=method,
        )
        try:
            with self.http.open(task, timeout=12) as response:
                assert response.status == status, path
                return json.load(response)
        except HTTPError as error:
            assert error.code == status, (path, error.code, error.read())
            return json.load(error)


def read_code(subject, recipient):
    message = MESSAGES.get(timeout=15)
    assert subject in str(message["Subject"])
    assert recipient in str(message["To"])
    return re.search(r"\b[A-Z2-7]{20,}\b", message.get_content()).group(0)


def exercise():
    root, user, guest = Role(), Role(), Role()
    assert guest.call("stats")["users"] == 1, "Run against a fresh isolated instance"
    root.call("auth/login", {"username": "admin", "password": os.environ["OJ_MAIL_SMOKE_PASSWORD"]})
    root.call("admin/smtp", {
        "smtpHost": "localhost", "smtpPort": 18826, "smtpEmail": "nojunk@example.org", "smtpSecurity": "SSL",
    }, method="PUT")
    root.call("admin/config", {"accountEmailEnabled": True}, method="PUT")
    name, email = "mail-fixture", "mail-fixture@example.org"
    old_password, new_password = "temporary-smoke-pass", "changed-smoke-pass"
    root.call("admin/users", {"username": name, "email": email, "password": old_password})
    user.call("auth/login", {"username": name, "password": old_password})
    user.call("me/email/verify/request", {"password": old_password})
    user.call("me/email/verify/confirm", {"code": read_code("邮箱验证", email)})
    assert user.call("me")["emailVerified"]
    generic = guest.call("auth/password-reset/request", {"username": "missing", "email": email})
    assert guest.call("auth/password-reset/request", {"username": name, "email": email}) == generic
    code = read_code("密码找回", email)
    guest.call("auth/password-reset/confirm", {"code": code, "password": new_password})
    guest.call("auth/password-reset/confirm", {"code": code, "password": old_password}, status=400)
    assert user.call("me")["id"] == 0
    guest.call("auth/login", {"username": name, "password": old_password}, status=400)
    guest.call("auth/login", {"username": name, "password": new_password})
    print("PASS: TLS email delivery, verified address, single-use recovery and session revocation")


if __name__ == "__main__":
    with TestRelay(sys.argv[1], sys.argv[2]) as relay:
        worker = threading.Thread(target=relay.serve_forever, daemon=True)
        worker.start()
        try:
            exercise()
        finally:
            relay.shutdown()
            worker.join(timeout=10)
