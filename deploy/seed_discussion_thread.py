"""Create a topic, answer and comment on the isolated acceptance site."""

import json
import os
from urllib.parse import urlencode

from seed_acceptance import Session, find


def main():
    password = os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"]
    author = Session("rank-sample1", password)
    reviewer = Session("rank-sample2", password)
    title = "【验收】读入整数时如何处理空格"
    rows = author.api("posts?" + urlencode({"kind": "discuss", "problem": "P1001", "q": title}))
    topic = find(rows, title) or author.api("posts", {
        "kind": "discuss", "problem": "P1001", "title": title,
        "body": "题目输入由空格分隔。遇到连续空格时，直接按单个空格切分会发生什么？",
    })
    answer_body = "在 Python 中使用 split() 可以合并连续空白，读取后再转成整数。"
    answers = reviewer.api(f"posts?parent={topic['id']}")
    answer = next((row for row in answers if row["body"] == answer_body), None)
    if answer is None:
        answer = reviewer.api("posts", {"parent": topic["id"], "body": answer_body})
    comment = "可以用输入「2  3」对照两种写法。"
    comments = author.api(f"posts?parent={answer['id']}")
    if not any(row["body"] == comment for row in comments):
        author.api("posts", {"parent": answer["id"], "body": comment})
    print(json.dumps({"topic": topic["id"], "answer": answer["id"]}, ensure_ascii=False))


if __name__ == "__main__":
    main()
