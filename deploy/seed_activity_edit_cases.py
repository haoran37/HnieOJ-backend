"""Add editable training and registered team samples to the loopback acceptance site."""

import json
import os
import time
from urllib.parse import urlencode

from seed_acceptance import PREFIX, Session, activity, find


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    first, second = Session("student1", password), Session("student2", password)
    now = int(time.time())
    start, end = now - 3600, now + 28 * 86400
    training = activity(
        admin, "training", "进阶练习编辑样例", "题单保留计分规则、原口令和已限定账号。",
        start=start, end=end, rule="OI", key="practice-review", accounts=[first.user["id"]],
        items=["P1001"], itemSettings=[{"problem": "P1001", "displayId": "R1", "displayTitle": "整数加法复练"}],
    )
    title = "已报名团队赛编辑样例"
    existing = find(admin.api("activities?" + urlencode({"kind": "contest", "q": title})), PREFIX + title)
    contest = activity(
        admin, "contest", title, "队伍已报名，可以修改比赛说明和显示信息。",
        start=start, end=end, rule="ACM", items=["P1001"], teamSize=3,
    )
    if not existing:
        admin.api(f"admin/activities/{contest}/team", {
            "name": "目录样例队", "members": [first.user["id"], second.user["id"]],
        }, "PUT")
    print(json.dumps({"training": training, "contest": contest}, ensure_ascii=False))


if __name__ == "__main__":
    main()
