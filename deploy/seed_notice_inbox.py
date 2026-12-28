"""Add targeted inbox examples to the loopback acceptance site."""

import os
from urllib.parse import urlencode

from seed_acceptance import Session, find


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    for username, topic, read in [
        ("student1", "竞赛训练签到", True),
        ("student1", "算法训练补交通知", False),
        ("student2", "第二班训练时间调整", False),
    ]:
        user = Session(username, password)
        title = "【验收】" + topic
        query = urlencode({"kind": "notice", "q": title})
        notice = find(user.api("posts?" + query), title)
        if not notice:
            admin.api("admin/notices", {
                "title": title, "body": "**本周训练**请核对线上题单与课程安排。",
                "recipients": [user.user["id"]],
            })
            notice = find(user.api("posts?" + query), title)
            if read:
                user.api(f"me/notices/{notice['id']}/read", {}, "PUT")
        print(username, title, notice["id"])


if __name__ == "__main__":
    main()
