"""Add a homeroom roster and college rename example to the acceptance site."""

import json
import os
import time

from seed_acceptance import Session, activity


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    teacher = Session("teacher1", password)
    catalog = admin.api("classes")
    if not any(row["collegeId"] == "981" for row in catalog):
        admin.api("admin/classes", [
            {"id": "981", "collegeId": "981", "college": "验收实验学院", "grade": "2026", "name": "实验01班"},
            {"id": "982", "collegeId": "981", "college": "验收实验学院", "grade": "2026", "name": "实验02班"},
        ], "PUT")
    now = int(time.time())
    homework_id = activity(
        teacher, "homework", "限定名单进阶练习", "这份作业只分发给软件一班名单中的学生。",
        start=now - 3600, end=now + 28 * 86400, rule="OI", items=["P1001"],
        classIds=["1"], accountNames=["student1"],
    )
    print(json.dumps({"homework": homework_id, "college": "981"}, ensure_ascii=False))


if __name__ == "__main__":
    main()
