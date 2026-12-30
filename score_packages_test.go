package main

import (
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestOfficialSimilarityPackages(t *testing.T) {
	a, r, u := testSite(t)
	u.call("GET", "/admin/jplag", nil, 403)
	u.call("POST", "/admin/jplag/pause", object{}, 403)
	r.post("/admin/jplag/pause", object{})
	if !strings.Contains(r.get("/admin/jplag"), "uninstalled") {
		t.Fatal("status")
	}
	if runtime.GOOS != "windows" || os.Getenv("HNIE_TEST_PACKAGE_DIR") == "" {
		return
	}
	v := jpCatalog(jpPlatform)[0].Version
	upload := func(kind, file string, want int) {
		t.Helper()
		f, err := os.Open(os.Getenv("HNIE_TEST_PACKAGE_DIR") + "/" + file)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		reader, writer := io.Pipe()
		defer reader.Close()
		m := multipart.NewWriter(writer)
		done := make(chan struct{})
		go func() {
			defer close(done)
			part, e := m.CreateFormFile("file", file)
			if e == nil {
				_, e = io.Copy(part, f)
			}
			m.Close()
			writer.CloseWithError(e)
		}()
		req := httptest.NewRequest("POST", "/api/admin/jplag/upload?version="+v+"&kind="+kind, reader)
		req.Header.Set("Content-Type", m.FormDataContentType())
		req.Header.Set("X-OJ-Request", "1")
		req.AddCookie(&http.Cookie{Name: "oj_session", Value: r.token})
		res := httptest.NewRecorder()
		r.h.ServeHTTP(res, req)
		reader.Close()
		<-done
		if res.Code != want {
			t.Fatalf("%s %d %s", kind, res.Code, res.Body.String())
		}
	}
	upload("jdk", "runtime.zip", 400)
	upload("jar", "tool.jar", 200)
	upload("jdk", "dev.zip", 200)
	upload("jar", "tool.jar", 409)
	r.call("POST", "/admin/jplag/use", object{"version": v}, 400)
	if _, _, _, err := a.jplagRuntime(""); err == nil {
		t.Fatal("unisolated")
	}
	// No version may disappear while a retained run refers to it.
	mustContestExec(t, a.db, `INSERT INTO activities(kind,title,body,rule,start,end,public,password,class,teamSize,freeze) VALUES('contest','test','','ACM',10,20,1,'','',1,0);
 INSERT INTO similarity_runs(activity,start,end,generation,version) VALUES(1,10,20,0,?)`, v)
	r.call("DELETE", "/admin/jplag/versions/"+v, nil, 409)
	s, err := a.jpLoad()
	if err != nil {
		t.Fatal(err)
	}
	s.Version = v
	if err = a.jpSave(s); err != nil {
		t.Fatal(err)
	}
	mustContestExec(t, a.db, "DELETE FROM similarity_runs")
	r.call("DELETE", "/admin/jplag/versions/"+v, nil, 409)
	if s.Enabled {
		t.Fatal("pause not retained")
	}
}
