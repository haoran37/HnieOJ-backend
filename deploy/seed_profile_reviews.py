"""Add profile change examples to the loopback acceptance site."""

import json
import os

from seed_acceptance import Session


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    samples = {}
    for username, name, state in [
        ("profile-pending", "资料待审", "pending"),
        ("profile-rejected", "资料已退回", "rejected"),
    ]:
        if not any(user["username"] == username for user in admin.api("admin/users?q=" + username)):
            admin.api("admin/users", {
                "username": username, "name": name, "password": password, "extra": {"classId": "1"},
            })
        user = Session(username, password)
        history = user.api("requests?kind=class")
        if not history:
            user.api("me/changes", {"name": name + "（更正）", "reason": "验收资料更正"})
            history = user.api("requests?kind=class")
            if state == "rejected":
                admin.api("admin/requests/" + str(history[0]["id"]), {
                    "approve": False, "reason": "请核对姓名后重新提交",
                }, "PUT")
                history = user.api("requests?kind=class")
        samples[username] = {"id": user.user["id"], "request": history[0]["id"], "state": history[0]["state"]}
    print(json.dumps(samples, ensure_ascii=False))


if __name__ == "__main__":
    main()
