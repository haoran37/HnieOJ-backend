"""Add fictional fixtures to the local acceptance instance, leaving existing rows intact."""

import json
import os
import time
from http.cookiejar import CookieJar
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import HTTPCookieProcessor, ProxyHandler, Request, build_opener

ORIGIN = "http://127.0.0.1:18802/api/"
PREFIX = "【验收】"


class Session:
    def __init__(self, username, password):
        self.client = build_opener(ProxyHandler({}), HTTPCookieProcessor(CookieJar()))
        self.user = self.api("auth/login", {"username": username, "password": password})

    def api(self, path, body=None, method=None):
        request = Request(
            ORIGIN + path,
            data=json.dumps(body).encode() if body is not None else None,
            method=method or ("GET" if body is None else "POST"),
            headers={"Content-Type": "application/json", "X-OJ-Request": "1"},
        )
        try:
            with self.client.open(request, timeout=12) as response:
                return json.load(response)
        except HTTPError as error:
            raise RuntimeError(f"{request.method} {path}: {error.read().decode()}") from error


def find(rows, title):
    return next((row for row in rows if row["title"] == title), None)


def upload_evidence(session):
    request = Request(
        ORIGIN + "me/evidence",
        data=b"%PDF-1.4\n% HnieOJ acceptance proof\n",
        method="POST",
        headers={"Content-Type": "application/pdf", "X-OJ-Request": "1"},
    )
    with session.client.open(request, timeout=12) as response:
        return json.load(response)["id"]


def post(session, kind, title, body, **fields):
    title = PREFIX + title
    query = urlencode({"kind": kind, "q": title, "manage": 1})
    return find(session.api("posts?" + query), title) or session.api(
        "posts", dict(kind=kind, title=title, body=body, published=True, **fields)
    )


def activity(admin, kind, title, body, **fields):
    title = PREFIX + title
    query = urlencode({"kind": kind, "q": title})
    existing = find(admin.api("activities?" + query), title)
    if existing:
        return existing["id"]
    return admin.api(
        "admin/activities",
        dict(kind=kind, title=title, body=body, public=True, **({"teamSize": 1} | fields)),
    )["id"]


def main():
    admin = Session("admin", os.environ["OJ_ACCEPTANCE_ADMIN_PASSWORD"])
    student = Session("student1", os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"])
    peer = Session("student2", os.environ["OJ_ACCEPTANCE_STUDENT_PASSWORD"])
    if admin.user["role"] != "ROOT" or any(
        account.user["role"] != "STUDENT" for account in (student, peer)
    ):
        raise RuntimeError("Acceptance accounts do not match the expected roles")
    now = int(time.time())
    start, end = now - 1800, now + 14 * 86400
    notice = post(
        admin, "announcement", "机房开放时间",
        "周三 14:00 至 17:00 开放。练习请从「整数运算入门」题单开始。",
        starts=start, ends=end, pinned=True,
    )
    news = post(
        admin, "news", "程序设计训练周开始",
        "本周主题为整数输入输出。先完成入门题单，再参加热身赛。",
    )
    post(admin, "news", "尚未发布的训练总结", "此稿仅在后台可见。", starts=end)
    discussion = post(
        student, "discuss", "负数输入需要特别处理吗？",
        "题目 P1001 的输入可能包含负整数。我使用分割并转换为整数的方法，是否可行？",
        problem="P1001",
    )["id"]
    answers = student.api(f"posts?parent={discussion}")
    if not answers:
        answer = peer.api(
            "posts", {"parent": discussion, "body": "可以。按空白字符分割，再将两个值转换成整数即可。"}
        )["id"]
        student.api("posts", {"parent": answer, "body": "已用负数样例验证，谢谢。"})
    title = PREFIX + "软件2501 作业提醒"
    if not find(admin.api("posts?" + urlencode({"kind": "notice", "manage": 1, "q": title})), title):
        admin.api(
            "admin/notices",
            {"title": title, "body": "请在截止前提交两道练习题。二班同学不会收到这条消息。", "classIDs": ["1"]},
        )
    training = activity(
        admin, "training", "整数运算入门", "练习标准输入、整数运算和样例验证。",
        rule="OI", tags=["入门", "输入输出"], trainingOrder=50, items=["P1001", "P1002"],
    )
    contest = activity(
        admin, "contest", "校园编程热身赛", "个人 ACM 赛。先读比赛公告，再报名参赛。",
        rule="ACM", start=start, end=end, freeze=30, items=["P1001", "P1002"],
        itemSettings=[{"problem": "P1001", "displayId": "A", "displayTitle": "两数之和"}],
    )
    cancel_practice = activity(
        admin, "contest", "赛前报名与取消练习", "尚未开始的团队赛，可用于核对报名、取消报名、重新报名和队长转交。",
        rule="ACM", start=now + 2 * 86400, end=now + 3 * 86400, teamSize=2,
        items=["P1001"], source=PREFIX + "验收站",
    )
    course = activity(
        admin, "homework", "软件2501 第一周作业", "面向软件2501。请完成两道题。",
        rule="OI", start=start, end=end, classIds=["1"], items=["P1001", "P1002"],
    )
    announcements = f"admin/activities/{contest}/announcements"
    if not find(admin.api(announcements), PREFIX + "赛前提醒"):
        admin.api(
            announcements,
            {"title": PREFIX + "赛前提醒", "body": "请确认语言与提交格式。比赛最后 30 分钟封榜。", "published": True},
        )
    if not find(admin.api(announcements), PREFIX + "赛后草稿"):
        admin.api(announcements, {"title": PREFIX + "赛后草稿", "body": "等待比赛结束后发布。", "published": False})
    student.api(f"activities/{training}/favorite", {"favorite": True})
    if not student.api(f"activities/{contest}")["activity"]["joined"]:
        student.api(f"activities/{contest}/join", {})
    for group in (training, contest, course):
        if not student.api(f"submissions?activity={group}&problem=P1001"):
            student.api("submissions", {
                "problem": "P1001", "activity": group, "language": "python",
                "code": "print(sum(map(int, input().split())))",
            })
    awards = student.api("requests")
    if not find(awards, PREFIX + "入门训练优秀学员"):
        admin.api("admin/awards", {
            "username": "student1", "title": PREFIX + "入门训练优秀学员", "body": "完成第一阶段输入输出训练。",
        })
    peer_requests = peer.api("requests")
    if not find(peer_requests, PREFIX + "课堂练习成就申请"):
        proof = upload_evidence(peer)
        peer.api("requests", {
            "kind": "award",
            "title": PREFIX + "课堂练习成就申请",
            "body": "二班学生提交的待审核样例。",
            "file": proof,
        })
    if not find(peer_requests, PREFIX + "程序设计竞赛获奖证明"):
        proof = upload_evidence(peer)
        peer.api("requests", {
            "kind": "award",
            "title": PREFIX + "程序设计竞赛获奖证明",
            "body": "附带 PDF 证明文件的待审核样例，可在个人设置查看审核进度与打回原因。",
            "file": proof,
        })
    print(json.dumps({
        "announcement": notice["id"], "news": news["id"], "discussion": discussion,
        "training": training, "contest": contest, "cancelPractice": cancel_practice, "homework": course,
    }, ensure_ascii=False))


if __name__ == "__main__":
    main()
