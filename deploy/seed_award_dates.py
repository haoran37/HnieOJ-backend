"""Add an award with a historical date to the loopback acceptance site."""

import os

from seed_acceptance import Session, find


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    student = Session("student1", os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"])
    uid = student.user["id"]
    title = "【验收】冬季训练赛优秀学员"
    if not find(student.api("requests?kind=award"), title):
        admin.api("admin/awards", {
            "uid": uid, "title": title, "body": "冬季训练赛队内表彰",
            "awarded": 1736496000,
        })
    print("Award example", uid, find(student.api("requests?kind=award"), title)["state"])


if __name__ == "__main__":
    main()
