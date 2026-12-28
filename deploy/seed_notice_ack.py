"""Add confirmation and first-login examples to the standalone acceptance site."""

import json
import os
import time
from urllib.parse import urlencode

from seed_acceptance import Session, post


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    now = int(time.time())
    notice = post(
        admin, "announcement", "训练周参与须知",
        "请在提交前阅读题目说明，保留测试用例，不要把账号或联系方式写进公开讨论。",
        starts=now - 30, ends=now + 14 * 86400, requireRead=True,
    )
    config = admin.api("admin/config")
    if not config.get("welcomeEnabled") and not config.get("welcomeBody"):
        admin.api("admin/config", {
            "welcomeEnabled": True, "welcomeRequired": True,
            "welcomeBody": "欢迎参加训练周。可以先打开「整数运算入门」题单，再完成本班作业。",
        }, "PUT")
    username = "welcome-new"
    users = admin.api("admin/users?" + urlencode({"q": username}))
    if not any(u["username"] == username for u in users):
        admin.api("admin/users", {
            "username": username, "name": "首次登录验收",
            "password": os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"],
            "extra": {"classId": "1"},
        })
    print(json.dumps({"requiredAnnouncement": notice["id"], "firstLoginAccount": username}))


if __name__ == "__main__":
    main()
