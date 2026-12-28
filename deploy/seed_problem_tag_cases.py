"""Add problem tag visibility examples to the loopback acceptance site."""

import json
import os
from urllib.parse import urlencode

from seed_acceptance import Session


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    examples = [
        ("TAG-SAMPLE", "【验收】加倍输入", True, ["输入输出验收"], "验收校内题"),
        ("TAG-PRIVATE", "【验收】私有录入样例", False, ["内部练习样例"], "验收内部来源"),
    ]
    for code, title, visible, tags, source in examples:
        existing = admin.api("admin/problems?" + urlencode({"q": code}))
        if not any(row["id"] == code for row in existing):
            admin.api("admin/problems", {
                "id": code, "title": title, "difficulty": 1, "tags": tags, "source": source,
                "public": visible, "body": "读入一个整数，输出它的两倍。",
                "input": "一个整数。", "output": "输入整数的两倍。",
                "examples": [{"input": "3", "output": "6"}],
                "tests": [{"input": "3", "output": "6"}, {"input": "-4", "output": "-8"}],
                "time": 1000, "memory": 256, "languages": ["python", "cpp"], "mode": "default",
            })
    groups = admin.api("admin/tag-groups")
    title = "验收标签分类"
    if not any(group["title"] == title for group in groups):
        tags = ["输入输出验收", "内部练习样例", "待分配的样例标签"]
        for group in groups:
            group["tags"] = [tag for tag in group["tags"] if tag not in tags]
        groups.append({"title": title, "tags": tags})
        admin.api("admin/tag-groups", groups, "PUT")
    print(json.dumps({"tagGroup": title, "problems": [row[0] for row in examples]}, ensure_ascii=False))


if __name__ == "__main__":
    main()
