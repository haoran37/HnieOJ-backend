"""Add team, protected training and upcoming contest cases on the isolated instance."""

import json
import os
import time

from seed_acceptance import Session, activity


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    student_password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    captain = Session("student1", student_password)
    teammate = Session("student2", student_password)
    now = int(time.time())
    team_contest = activity(
        admin, "contest", "双人团队赛",
        "每队两人。队长建队后从比赛页获取邀请码，队员输入队名与邀请码报名。",
        rule="ACM", start=now - 1800, end=now + 14 * 86400, items=["P1001", "P1002"],
        teamSize=2,
    )
    practice = activity(
        admin, "training", "口令练习",
        "使用专用验收口令加入后查看题面，未加入用户只能查看说明。",
        rule="OI", key="practice-2501", items=["P1001", "P1002"], tags=["访问权限"],
    )
    upcoming = activity(
        admin, "contest", "未开始的个人赛",
        "允许提前报名。开始后开放比赛题目。",
        rule="ACM", start=now + 7 * 86400, end=now + 7 * 86400 + 7200, items=["P1001"],
    )
    contest = f"activities/{team_contest}"
    team_name = "二进制搭档"
    if not captain.api(contest)["activity"]["joined"]:
        captain.api(contest + "/join", {"team": team_name})
    team = captain.api(contest + "/my-team")
    assert team["name"] == team_name and team.get("invite")
    if not teammate.api(contest)["activity"]["joined"]:
        teammate.api(contest + "/join", {"team": team_name, "invite": team["invite"]})
    for student in (captain, teammate):
        if not student.api(f"submissions?activity={team_contest}&problem=P1001"):
            student.api("submissions", {
                "problem": "P1001", "activity": team_contest, "language": "python",
                "code": "print(sum(map(int, input().split())))",
            })
    print(json.dumps({"teamContest": team_contest, "protectedTraining": practice, "upcomingContest": upcoming}))


if __name__ == "__main__":
    main()
