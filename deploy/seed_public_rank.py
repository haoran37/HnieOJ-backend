"""Submit reproducible practice runs on the isolated acceptance site."""

import json
import os
import time

from seed_acceptance import Session


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    interval = admin.api("admin/config")["submissionInterval"]
    classes = {group["id"]: group for group in admin.api("classes")}
    for username, class_id, programs in [
        ("rank-sample1", "1", [
            ("print(sum(map(int,input().split())))", "Accepted"),
            ("a,b=map(int,input().split());print(a+b)", "Accepted"),
            ("print(0)", "Wrong Answer"),
        ]),
        ("rank-sample2", "2", [("print(sum(map(int,input().split())))", "Accepted")]),
    ]:
        if class_id not in classes:
            raise RuntimeError("Acceptance class catalog has not been initialized")
        if not any(user["username"] == username for user in admin.api("admin/users?q=" + username)):
            admin.api("admin/users", {
                "username": username, "name": f"排名验收{class_id}班",
                "password": password, "extra": {"classId": class_id},
            })
        account = Session(username, password)
        if account.api("me/welcome"):
            account.api("me/welcome/read", {}, "PUT")
        while pending := account.api("me/announcements/required"):
            account.api(f"me/announcements/{pending[0]['id']}/read", {}, "PUT")
        existing = {}
        for row in account.api("submissions?problem=P1001&username=" + username):
            detail = account.api(f"submissions/{row['id']}")
            if not detail["activity"]:
                existing[detail["code"]] = detail["id"]
        for index, (program, want) in enumerate(programs, 1):
            code = f"# HnieOJ rank fixture {index}\n{program}\n"
            submission = existing.get(code)
            if submission is None:
                latest = account.api("submissions?username=" + username + "&size=1")
                if latest:
                    time.sleep(max(0, latest[0]["created"] + interval - int(time.time())))
                submission = account.api("submissions", {
                    "problem": "P1001", "language": "python", "code": code,
                })["id"]
            for _ in range(40):
                row = account.api(f"submissions/{submission}")
                if row["status"] not in {"Pending", "Running", "Compiling"}:
                    break
                time.sleep(1)
            if row["status"] != want:
                raise RuntimeError(f"Submission {submission} got {row['status']}, expected {want}")
        rows = account.api(f"rank?classId={class_id}&q={username}")
        if len(rows) != 1 or rows[0]["total"] != len(programs):
            raise RuntimeError("Practice rank does not match the acceptance submissions")
        print(json.dumps(rows[0], ensure_ascii=False), flush=True)


if __name__ == "__main__":
    main()
