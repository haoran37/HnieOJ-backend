package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashboardMetrics(t *testing.T) {
	total, idle, ok := dashboardTicks("cpu  10 2 3 60 5 1 4 15 7 3\ncpu0")
	if !ok || total != 100 || idle != 65 {
		t.Fatal(total, idle)
	}
	mem := dashboardMemory("MemTotal: 100 kB\nMemAvailable: 30 kB")
	if mem["percent"] != float64(70) || dashboardMemory("MemTotal: 100 kB") != nil {
		t.Fatal(mem)
	}
}

func TestDashboardOperations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"BuildVersion":"test"}`))
	}))
	defer server.Close()
	t.Setenv("OJ_JUDGE_ADDR", strings.TrimPrefix(server.URL, "http://"))
	a, root, user := testSite(t)
	status := func() object {
		var o object
		if err := json.Unmarshal([]byte(root.get("/admin/dashboard?view=status")), &o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	if o := status(); o["reachable"] != true || o["completed"] != float64(0) || o["storage"] == nil {
		t.Fatal(o)
	}
	var dash object
	if err := json.Unmarshal([]byte(root.get("/admin/dashboard")), &dash); err != nil {
		t.Fatal(err)
	}
	if j := dash["operations"].(object)["judge"].(object); j["reachable"] != true || j["version"] != "test" {
		t.Fatal(dash)
	}
	server.Close()
	_, err := a.db.Exec(`UPDATE users SET role='TEACHER' WHERE username='alice';
 INSERT INTO submissions(uid,problem,language,code,status,created,time,attempts) VALUES
 (2,'P1001','python','','Pending',unixepoch()-90,9999,0),
 (2,'P1001','python','','Pending',unixepoch()-990,0,1),
 (2,'P1001','python','','Compiling',unixepoch(),0,1),
 (2,'P1001','python','','System Error',unixepoch(),0,1);
 INSERT INTO requests(uid,kind,title,body) VALUES(2,'award','a','b')`)
	if err != nil {
		t.Fatal(err)
	}
	user.call("GET", "/admin/dashboard?view=status", nil, 403)
	if body := user.get("/admin/dashboard"); strings.Contains(body, "operations") {
		t.Fatal(body)
	}
	if err := json.Unmarshal([]byte(root.get("/admin/dashboard")), &dash); err != nil {
		t.Fatal(err)
	}
	ops := dash["operations"].(object)
	if j := ops["judge"].(object); j["reachable"] != false || j["version"] != "" {
		t.Fatal(dash)
	}
	if r := ops["reviews"].(object); r["award"] != float64(1) {
		t.Fatal(dash)
	}
	o := status()
	q := o["queue"].(object)
	if o["reachable"] != false || o["failures"] != float64(1) || len(o["recent"].([]any)) != 1 || q["waiting"] != float64(2) || q["running"] != float64(1) || q["lowerBound"] != true || q["longestSeconds"].(float64) < 90 || q["longestSeconds"].(float64) > 120 {
		t.Fatal(o)
	}
}

func TestDashboardStorageAndRejudge(t *testing.T) {
	a, _, _ := testSite(t)
	_, err := a.db.Exec(`UPDATE problems SET tests='[{"input":"题","output":"1"}]';
 UPDATE problems SET tests='{"pairs":[{"inputSize":3,"outputSize":1}]}' WHERE id='P1001';
 INSERT INTO submissions(uid,problem,language,code,created,revision) VALUES(2,'P1001','python','',unixepoch()-86000,1);
 INSERT INTO rejudges(operator,problem,since,until,created) VALUES('admin','P1001',0,0,unixepoch()-15);
 INSERT INTO rejudge_items(task,submission,revision,original) SELECT last_insert_rowid(),id,1,'Accepted' FROM submissions;`)
	if err != nil {
		t.Fatal(err)
	}
	var count int64
	if err = a.db.QueryRow("SELECT count(*) FROM problems").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if storage := dashboardStorage(a.db); storage["tests"] != count*4 || storage["images"] == nil {
		t.Fatal(storage)
	}
	queue, err := dashboardQueue(a.db)
	if err != nil || queue["lowerBound"] != false || queue["longestSeconds"].(int64) < 15 || queue["longestSeconds"].(int64) > 45 {
		t.Fatal(queue, err)
	}
}
