"""Create a finished contest and grant a sample award on the loopback acceptance instance."""

import json
import os
import time
from urllib.parse import urlencode

from seed_acceptance import Session, activity


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    students = [Session(name, password) for name in ("student1", "student2")]
    ids = [s.user["id"] for s in students]
    now = int(time.time())
    contest = activity(
        admin, "contest", "往届双人交流赛",
        "这是一场已结束的示例比赛，用于验收参赛成就、个人成就记录和重复授予。",
        rule="ACM", start=now - 7 * 86400, end=now - 7 * 86400 + 7200,
        items=["P1001"], teamSize=2,
    )
    route = f"admin/activities/{contest}"
    if not admin.api(route + "/members"):
        admin.api(route + "/team", {"name": "交流赛样例队", "members": ids}, "PUT")
    award = "【验收】双人交流赛团队成就"
    result = admin.api(
        route + "/awards",
        {"ids": ids, "title": award, "body": "同队两名参赛成员均获授成就。"},
    )
    assert result["created"] + result["skipped"] == 2
    for student in students:
        profile = student.api("users/" + str(student.user["id"]))
        assert profile["awards"].count(award) == 1
    users = admin.api("admin/users?" + urlencode({"q": "teacher2"}))
    if not any(row["username"] == "teacher2" for row in users):
        teacher_id = admin.api("admin/users", {
            "username": "teacher2", "name": "二班验收教师", "password": password,
        })["id"]
        admin.api("admin/permissions", {"ids": [teacher_id], "role": "TEACHER"}, "PUT")
    if not admin.api("classes/2/staff"):
        admin.api("admin/classes/2/staff", {"teacher": "teacher2"}, "PUT")
    homework = activity(
        admin, "homework", "软件2502 第二周作业", "用来核对不同班级教师的统计与源码访问范围。",
        rule="OI", start=now - 1800, end=now + 14 * 86400, classIds=["2"], items=["P1002"],
    )
    first = Session("teacher1", password)
    second = Session("teacher2", password)
    scope = f"activities/{homework}"
    assert "stats" not in first.api(scope)
    assert second.api(scope)["stats"]["studentCount"] >= 1
    peer = students[1]
    submissions = peer.api(f"submissions?activity={homework}&problem=P1002")
    run = submissions[0] if submissions else peer.api("submissions", {
        "activity": homework, "problem": "P1002", "language": "python",
        "code": "input()\na=list(map(int,input().split()))\nprint(max(abs(x-y) for x,y in zip(a,a[1:])))",
    })
    for _ in range(45):
        status = peer.api(f"submissions/{run['id']}")["status"]
        if status not in ("Pending", "Running", "Compiling"):
            assert status == "Accepted", status
            break
        time.sleep(0.5)
    else:
        raise RuntimeError("Acceptance homework timed out")
    assert second.api(f"submissions/{run['id']}")["status"] == "Accepted"
    assert not first.api(f"submissions?activity={homework}")
    assert second.api(scope)["stats"]["submittedCount"] >= 1

    print(json.dumps({
        "finishedContest": contest, "award": award, "secondClassHomework": homework, "homeworkSubmission": run["id"], **result,
    }, ensure_ascii=False))


if __name__ == "__main__":
    main()
