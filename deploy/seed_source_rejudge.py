"""Submit and rejudge a source file on the loopback acceptance site."""

import json
import os
import time
from urllib.request import Request
from uuid import uuid4

from seed_acceptance import ORIGIN, Session


def submit_file(account, code):
    boundary = uuid4().hex
    parts = [
        f'--{boundary}\r\nContent-Disposition: form-data; name="problemCode"\r\n\r\nP1001\r\n',
        f'--{boundary}\r\nContent-Disposition: form-data; name="language"\r\n\r\npython\r\n',
        f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="solution.py"\r\n'
        f'Content-Type: text/plain\r\n\r\n{code}\r\n',
        f'--{boundary}--\r\n',
    ]
    request = Request(ORIGIN + "submissions", data="".join(parts).encode(), headers={
        "X-OJ-Request": "1", "Content-Type": f"multipart/form-data; boundary={boundary}",
    })
    with account.client.open(request, timeout=15) as response:
        return json.load(response)["id"]


def wait_for_result(account, submission):
    for _ in range(60):
        row = account.api(f"submissions/{submission}")
        if row["status"] not in {"Pending", "Running", "Compiling"}:
            if row["status"] != "Accepted":
                raise RuntimeError(f"Unexpected evaluation status: {row['status']}")
            return row
        time.sleep(1)
    raise TimeoutError(f"Submission {submission} remained in the queue")


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    name = "source-sample"
    if not any(u["username"] == name for u in admin.api("admin/users?q=" + name)):
        admin.api("admin/users", {"username": name, "name": "源码文件验收", "password": password})
    account = Session(name, password)
    if account.api("me/welcome"):
        account.api("me/welcome/read", {}, "PUT")
    while pending := account.api("me/announcements/required"):
        account.api(f"me/announcements/{pending[0]['id']}/read", {}, "PUT")
    code = "# HnieOJ source file fixture\nprint(sum(map(int,input().split())))\n"
    submission = None
    for row in account.api("submissions?problem=P1001&username=" + name):
        detail = account.api(f"submissions/{row['id']}")
        if detail["code"] == code and not detail["activity"]:
            submission = row["id"]
            break
    if submission is None:
        submission = submit_file(account, code)
    result = wait_for_result(account, submission)
    if not result["revision"]:
        task = admin.api("admin/rejudge", {"id": submission})
        result = wait_for_result(account, submission)
        items = admin.api(f"admin/rejudge/{task['id']}?all=1&paged=1")
        assert items["total"] == 1 and items["rows"][0]["currentStatus"] == "Accepted"
        print(json.dumps({"task": task["id"], "submission": submission, "result": result["status"]}))
    else:
        print(json.dumps({"submission": submission, "result": result["status"], "revision": result["revision"]}))


if __name__ == "__main__":
    main()
