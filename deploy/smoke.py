"""Run on a fresh staging instance. Creates real submissions under the admin account."""
import json
import os
from http.cookiejar import CookieJar
from pathlib import Path
import time
from urllib.request import HTTPCookieProcessor, Request, build_opener

client = build_opener(HTTPCookieProcessor(CookieJar()))


def api(path, data=None):
    req = Request("http://127.0.0.1:8800/api/" + path,
                  data=json.dumps(data).encode() if data is not None else None,
                  headers={"X-OJ-Request": "1", "Content-Type": "application/json"})
    with client.open(req, timeout=95) as response:
        return json.load(response)


def wait_for(sid, expected):
    for _ in range(180):
        s = api("submissions/" + str(sid))
        if s["status"] not in ("Pending", "Running", "Compiling"):
            print(sid, s["language"], s["status"], s["time"], s["memory"], (s["message"] or "")[:400],flush=True)
            return s["status"] == expected
        time.sleep(0.5)
    raise TimeoutError(sid)


if __name__ == "__main__":
    pw = os.getenv("OJ_ADMIN_PASSWORD") or Path("data/initial-password.txt").read_text().strip()
    api("auth/login", {"username": "admin", "password": pw})
    print(api("admin/judge"),flush=True)
    examples = [
        ("cpp", "#include <iostream>\nint main(){int a,b;std::cin>>a>>b;std::cout<<a+b;}"),
        ("c", '#include <stdio.h>\nint main(){int a,b;scanf("%d%d",&a,&b);printf("%d",a+b);}'),
        ("python", "print(sum(map(int,input().split())))"),
        ("go", 'package main\nimport "fmt"\nfunc main(){var a,b int;fmt.Scan(&a,&b);fmt.Println(a+b)}'),
        ("java", 'import java.util.*;public class Main {public static void main(String[] a){Scanner s=new Scanner(System.in);System.out.println(s.nextInt()+s.nextInt());}}'),
        ("python", "print(0)"),
        ("cpp", "int main( {}"),
    ]
    ok = True
    for (lang, code), expected in zip(examples, ["Accepted"]*5+["Wrong Answer", "Compile Error"]):
        sid = api("submissions", {"problem":"P1001","language":lang,"code":code})["id"]
        ok &= wait_for(sid, expected)
    print(api("admin/rejudge", {"id":sid}),flush=True)
    ok &= wait_for(sid,"Compile Error")
    api("auth/logout",{})
    raise SystemExit(0 if ok else 1)
