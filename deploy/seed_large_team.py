"""Create a four-person team and disposable teams on the acceptance instance."""

import json
import os
import time

from seed_acceptance import Session, activity


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    now = int(time.time())
    contest = activity(
        admin, "contest", "四人组队验收",
        "后台可查看四名队员；两支试删队可用于检查批量操作。",
        rule="ACM", start=now + 3600, end=now + 86400 * 14, teamSize=4, items=["P1001"],
    )
    base = f"admin/activities/{contest}"
    existing = admin.api(base + "/members")
    assigned = {member["id"] for member in existing}
    for team, accounts in [
        ("四人练习队", ["student1", "student2", "rank-sample1", "rank-sample2"]),
        ("试删队一", ["teacher1"]),
        ("试删队二", ["teacher2"]),
    ]:
        if any(row["team"] == team for row in existing):
            continue
        ids = [admin.api("admin/participant?q=" + username)["uid"] for username in accounts]
        if assigned.intersection(ids):
            continue
        admin.api(base + "/team", {"name": team, "members": ids}, "PUT")
        assigned.update(ids)
    teams = {}
    for row in admin.api(base + "/members"):
        teams[row["team"]] = teams.get(row["team"], 0) + 1
    print(json.dumps({"contest": contest, "teams": teams}, ensure_ascii=False))


if __name__ == "__main__":
    main()
