"""Add editorial workflow fixtures on the loopback acceptance site."""

import json
import os
import time
from urllib.parse import urlencode

from seed_acceptance import Session, find


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    now = int(time.time())
    fixtures = [
        ("announcement", "【验收】机房设备检查草稿", False, 0, 0),
        ("announcement", "【验收】训练室开放预告", True, now + 7 * 86400, 0),
        ("announcement", "【验收】上周机房开放公告", True, now - 14 * 86400, now - 7 * 86400),
        ("news", "【验收】校内程序设计交流会报道草稿", False, 0, 0),
    ]
    ids = {}
    for kind, title, published, starts, ends in fixtures:
        rows = admin.api("posts?" + urlencode({"kind": kind, "manage": 1, "q": title}))
        row = find(rows, title) or admin.api("posts", {
            "kind": kind, "title": title, "published": published, "starts": starts, "ends": ends,
            "body": "这是独立验收站的资讯样例。可在后台调整展示时间和发布状态，核对前台访问结果。",
        })
        ids[title] = row["id"]
    print(json.dumps(ids, ensure_ascii=False))


if __name__ == "__main__":
    main()
