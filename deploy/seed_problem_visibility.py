"""Create a private problem and its contest on the isolated acceptance site."""

import json
import os
import time

from seed_acceptance import Session, activity


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    problem = "SAMPLE-PRIVATE"
    existing = admin.api("admin/problems?q=" + problem)
    if not any(row["id"] == problem for row in existing):
        admin.api("admin/problems", {
            "id": problem, "title": "【验收】区间长度", "public": False, "difficulty": 1,
            "body": "给出整数 L 和 R，求闭区间 [L,R] 内整数的个数。保证 L≤R。",
            "input": "一行两个整数 L R。", "output": "输出一个整数。",
            "examples": [{"input": "2 5", "output": "4"}],
            "tests": [{"input": "2 5", "output": "4"}, {"input": "3 3", "output": "1"}],
            "time": 1000, "memory": 256, "mode": "default", "languages": ["cpp", "python"],
            "source": "独立验收",
        })
    now = int(time.time())
    student = admin.api("admin/participant?q=student1")
    contest = activity(
        admin, "contest", "私有题访问验收", "报名后从赛事题目列表打开私有题。",
        rule="ACM", start=now - 60, end=now + 14 * 86400, items=[problem], accounts=[student["uid"]],
    )
    print(json.dumps({"problem": problem, "contest": contest}, ensure_ascii=False))


if __name__ == "__main__":
    main()
