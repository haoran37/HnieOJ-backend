package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDashboardTrendRangeAndCompletedResults(t *testing.T) {
	a, root, student := testSite(t)
	now := time.Now().In(time.FixedZone("CST", 8*3600))
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	older := today.AddDate(0, 0, -29).Unix()
	for _, run := range []struct {
		created, judged int64
		status          string
		runtime         int
	}{
		{older, older, "Accepted", 200},
		{today.Unix() - 10, now.Unix(), "Accepted", 40},
		{today.Unix(), now.Unix(), "System Error", 0},
		{today.Unix(), 0, "Pending", 999},
	} {
		if _, err := a.db.Exec("INSERT INTO submissions(uid,problem,language,code,created,judged,status,time) VALUES(2,'P1001','python','print(0)',?,?,?,?)", run.created, run.judged, run.status, run.runtime); err != nil {
			t.Fatal(err)
		}
	}
	student.call("GET", "/admin/dashboard?days=30", nil, 403)
	var data struct {
		Trend []struct {
			Date        string
			Submissions int
		}
		Core   struct{ TodaySubmissions int }
		Health struct {
			CompletedToday, Measured24h, AvgJudgeTime24h int
			JudgeSuccessRate                             float64
		}
	}
	for _, days := range []string{"7", "30"} {
		body := root.get("/admin/dashboard?days=" + days)
		if err := json.Unmarshal([]byte(body), &data); err != nil {
			t.Fatal(err)
		}
		if len(data.Trend) != int(number(days)) || data.Trend[len(data.Trend)-1].Submissions != 2 ||
			data.Core.TodaySubmissions != 2 || data.Health.CompletedToday != 2 ||
			data.Health.Measured24h != 1 || data.Health.AvgJudgeTime24h != 40 || data.Health.JudgeSuccessRate != 0.5 {
			t.Fatal(body)
		}
		if days == "30" && data.Trend[0].Submissions != 1 {
			t.Fatal(body)
		}
	}
	submission := object{"problem": "P1001", "language": "python", "code": "print(0)"}
	student.post("/submissions", submission)
	root.call("PUT", "/admin/config", object{"websiteName": "验收评测站", "logoUrl": "/favicon.ico", "icpCode": "测试备案", "submissionInterval": 60}, 200)
	student.call("GET", "/admin/audit?q=site.config&paged=1", nil, 403)
	if body := root.get("/admin/audit?q=SITE.CONFIG&paged=1&size=1"); !strings.Contains(body, `"total":1`) || !strings.Contains(body, `"action":"site.config"`) {
		t.Fatal(body)
	}
	if body := root.get("/admin/audit?q=absent&paged=1"); !strings.Contains(body, `"total":0`) {
		t.Fatal(body)
	}
	if body := student.get("/config"); !strings.Contains(body, "验收评测站") || !strings.Contains(body, "测试备案") || !strings.Contains(body, "/favicon.ico") {
		t.Fatal(body)
	}
	if body := student.call("POST", "/submissions", submission, 400); !strings.Contains(body, "提交过快") {
		t.Fatal(body)
	}
	root.call("PUT", "/admin/config", object{"submissionInterval": 0}, 200)
	student.post("/submissions", submission)
}
