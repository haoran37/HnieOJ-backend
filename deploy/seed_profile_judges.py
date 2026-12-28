"""Add avatar and legacy judge fixtures to the loopback acceptance instance."""

import json
import os
import struct
import time
import zlib
from io import BytesIO
from urllib.error import HTTPError
from urllib.request import Request
from urllib.parse import urlencode
from zipfile import ZIP_DEFLATED, ZipFile

from seed_acceptance import ORIGIN, Session


def binary(session, route, data, method="POST"):
    req = Request(ORIGIN + route, data=data, method=method, headers={"X-OJ-Request": "1"})
    with session.client.open(req, timeout=15) as response:
        return json.load(response)


def avatar(color):
    def chunk(kind, data):
        return struct.pack("!I", len(data)) + kind + data + struct.pack("!I", zlib.crc32(kind + data))

    side = 48
    header = struct.pack("!2I5B", side, side, 8, 2, 0, 0, 0)
    scanline = b"\0" + bytes(color) * side
    return b"\x89PNG\r\n\x1a\n" + (
        chunk(b"IHDR", header) + chunk(b"IDAT", zlib.compress(scanline * side)) + chunk(b"IEND", b"")
    )


PROGRAMS = [
    {
        "problemCode": "LEGACY-SPJ",
        "title": "【验收】旧版特判：输出任意等和分拆",
        "description": "读入整数 N，输出任意两个整数，使其和为 N。",
        "judgeMode": "spj",
        "spjLanguage": "python3",
        "spjProtocol": "hnieoj-result-json-v1",
        "spjCode": """import json, sys
from pathlib import Path
n = int(Path(sys.argv[1]).read_text())
try:
    a, b = map(int, Path(sys.argv[3]).read_text().split())
    ok = a + b == n
except ValueError:
    ok = False
Path(sys.argv[4]).write_text(json.dumps(dict(status='accepted' if ok else 'wrong_answer',score=100 if ok else 0)))
""",
    },
    {
        "problemCode": "LEGACY-INTERACTIVE",
        "title": "【验收】旧版交互：问答加一",
        "description": "从交互器读取一个整数，输出该数加一，并刷新输出。",
        "judgeMode": "interactive",
        "interactorLanguage": "python3",
        "interactorProtocol": "hnieoj-result-json-v1",
        "interactorCode": """import json, sys
from pathlib import Path
n = int(Path(sys.argv[1]).read_text())
print(n, flush=True)
ok = input().strip() == str(n + 1)
Path(sys.argv[3]).write_text(json.dumps(dict(status='accepted' if ok else 'wrong_answer',score=100 if ok else 0)))
""",
    },
]


def package(record):
    metadata = {
        "difficulty": 0, "timeLimit": 1500, "memoryLimit": 256, "auth": 1,
        "source": "独立验收", "isRemoveEndBlank": True, "ioScore": 100,
    } | record
    cases = BytesIO()
    with ZipFile(cases, "w", ZIP_DEFLATED) as archive:
        archive.writestr("1.in", "7\n")
        archive.writestr("1.out", "8\n" if record["judgeMode"] == "interactive" else "7 0\n")
    manifest = {
        "format": "hnieoj-problem-export-v1",
        "problems": [{
            "problem": metadata, "hasTestdata": True, "testdataPath": "testdata/main.zip",
            "tags": ["导入验收"],
        }],
    }
    output = BytesIO()
    with ZipFile(output, "w", ZIP_DEFLATED) as archive:
        archive.writestr("manifest.json", json.dumps(manifest, ensure_ascii=False))
        archive.writestr("testdata/main.zip", cases.getvalue())
    return output.getvalue()


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    student = Session("student1", os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"])
    peer = Session("student2", os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"])
    for account, color in [(student, (45, 110, 180)), (peer, (75, 149, 119))]:
        if not account.api("me").get("avatar"):
            binary(account, "me/avatar", avatar(color), "PUT")
        assert account.api("me")["avatar"].startswith("/api/users/")
    news = admin.api("posts?" + urlencode({"kind": "news", "q": "【验收】程序设计训练周开始"}))
    if news:
        post_id = news[0]["id"]
        files = admin.api(f"posts/{post_id}/attachments?manage=1")
        if not any(row["name"] == "训练周样例色卡.png" for row in files):
            binary(admin, f"admin/posts/{post_id}/attachments?" + urlencode({"name": "训练周样例色卡.png"}), avatar((45, 110, 180)))
        assert student.api(f"posts/{post_id}/attachments")
    for record, source in zip(PROGRAMS, ["print(int(input()),0)", "print(int(input())+1,flush=True)"]):
        problem_id = record["problemCode"]
        try:
            binary(admin, "admin/problems/import", package(record))
        except HTTPError as err:
            if err.code != 409:
                raise
        detail = student.api("problems/" + problem_id)
        assert "checker" not in detail and "tests" not in detail
        rows = student.api(f"submissions?problem={problem_id}&username=student1")
        submission = rows[0] if rows else student.api(
            "submissions", {"problem": problem_id, "language": "python", "code": source}
        )
        for _ in range(60):
            status = student.api(f"submissions/{submission['id']}")["status"]
            if status not in ("Pending", "Running", "Compiling"):
                assert status == "Accepted", (problem_id, status)
                break
            time.sleep(.5)
        else:
            raise RuntimeError("Timed out waiting for " + problem_id)
        print(problem_id, submission["id"], status)


if __name__ == "__main__":
    main()
