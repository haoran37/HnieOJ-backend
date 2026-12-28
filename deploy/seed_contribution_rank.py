"""Add publicly voted discussion examples to the isolated acceptance site."""

import os
from urllib.parse import urlencode

from seed_acceptance import Session, find


def main():
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    first = Session("rank-sample1", password)
    second = Session("rank-sample2", password)
    for author, voter, title, body in [
        (first, second, "【验收】整数之和的边界用例", "建议在题目 P1001 中同时覆盖零、负数和一正一负。"),
        (second, first, "【验收】练习与比赛的提交记录", "题库练习计入站点排名。比赛提交随比赛榜单查看。"),
    ]:
        feed = "posts?" + urlencode({"kind": "discuss", "q": title})
        existing = find(author.api(feed), title)
        post_id = existing["id"] if existing else author.api("posts", {
            "kind": "discuss", "problem": "P1001", "title": title, "body": body,
        })["id"]
        if voter.api(f"posts/{post_id}")["direction"] != 1:
            voter.api(f"posts/{post_id}/vote", {"direction": 1})
        rows = voter.api("rank?" + urlencode({
            "by": "contribution", "q": author.user["username"],
        }))
        if len(rows) != 1 or rows[0]["points"] < 1:
            raise RuntimeError("Public vote missing from contribution ranking")
        print(f"{rows[0]['username']}: public discussion {post_id}, {rows[0]['points']} point(s)")


if __name__ == "__main__":
    main()
