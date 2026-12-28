"""Add pending, approved and rejected examples to the loopback acceptance site."""

import json
import os
from urllib.parse import urlencode

from seed_acceptance import Session


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    group = next(row for row in admin.api("classes") if row["id"] == "1")
    configs = admin.api("admin/config")
    examples = [
        ("review-pending", "待审核样例", None),
        ("review-approved", "已通过样例", True),
        ("review-rejected", "已打回样例", False),
    ]
    rows = {u["username"]: u for u in admin.api("admin/registrations?q=review-")}
    if any(username not in rows for username, _, _ in examples):
        admin.api("admin/config", {"registration": "review", "allowedEmailSuffixes": ["example.org"]}, "PUT")
        try:
            for username, name, approval in examples:
                if username in rows:
                    continue
                account = admin.api("auth/register", {
                    "username": username, "password": password, "name": name,
                    "email": username + "@example.org", "extra": {
                        "qq": "123456", "classId": group["id"], "collegeId": group["collegeId"], "grade": group["grade"],
                    },
                })
                if approval is not None:
                    admin.api("admin/registrations", {
                        "ids": [account["id"]], "approve": approval, "reason": "请核对申请的行政班级",
                    }, "PUT")
        finally:
            admin.api("admin/config", {
                "registration": configs["registration"],
                "allowedEmailSuffixes": configs["allowedEmailSuffixes"],
            }, "PUT")
    rows = admin.api("admin/registrations?" + urlencode({"q": "review-"}))
    print(json.dumps({row["username"]: row["state"] for row in rows}, ensure_ascii=False))


if __name__ == "__main__":
    main()
