package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"reflect"
	"strings"
	"testing"
)

func makeProblemArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for name, contents := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = entry.Write([]byte(contents)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestLegacyProblemImport(t *testing.T) {
	_, root, student := testSite(t)
	cases := makeProblemArchive(t, map[string]string{"1.in": "2 3\n", "1.out": "5\n"})
	p := object{"problemCode": "legacy-1", "title": "旧版题目", "description": "求和", "judgeMode": "default", "difficulty": 0, "auth": 1, "timeLimit": 1000, "memoryLimit": 256, "examples": `[{"in":"1 2","out":"3"}]`}
	entry := func(p object) object {
		return object{"problem": p, "tags": []string{"输入输出"}, "hasTestdata": true, "testdataPath": "testdata/a.zip"}
	}
	bundle := func(entries ...object) []byte {
		manifest := encode(object{"format": "hnieoj-problem-export-v1", "problems": entries})
		return makeProblemArchive(t, map[string]string{"manifest.json": manifest, "testdata/a.zip": string(cases)})
	}
	endpoint := "/admin/problems/import"
	student.binary("POST", endpoint, bundle(entry(p)), 403)
	root.binary("POST", endpoint, bundle(entry(p)), 200)
	detail := student.get("/problems/legacy-1")
	if !strings.Contains(detail, `"difficulty":2`) || !strings.Contains(detail, "1 2") || strings.Contains(detail, "2 3") {
		t.Fatal(detail)
	}
	another := object{}
	for key, value := range p {
		another[key] = value
	}
	another["problemCode"] = "legacy-2"
	root.binary("POST", endpoint, bundle(entry(another), entry(p)), 409)
	root.call("GET", "/admin/problems/legacy-2", nil, 404)
	another["judgeMode"] = "spj"
	root.binary("POST", endpoint, bundle(entry(another)), 400)
	root.call("GET", "/admin/problems/legacy-2", nil, 404)
}

func TestNativeArchiveRoundtrip(t *testing.T) {
	a, root, alice := testSite(t)
	var p problem
	if err := json.Unmarshal([]byte(root.get("/admin/problems/P1001")), &p); err != nil {
		t.Fatal(err)
	}
	p.Tests = fixturePairs(t, a, p)
	p.TestData = nil
	p.ID = "media-example"
	root.post("/admin/problems", p)
	png := sampleImage(t, 3, 3)
	root.binary("POST", "/admin/problems/media-example/images", png, 200)
	p.Body += "\n\n![sample](/api/resources/1)"
	root.call("PUT", "/admin/problems/media-example", p, 200)
	// The upload pipeline re-encodes PNGs. Verify pixels against the source,
	// then require the exported and restored stored representation to match.
	normalized := alice.get("/resources/1")
	original, _, err := image.Decode(bytes.NewReader(png))
	if err != nil {
		t.Fatal(err)
	}
	decoded, _, err := image.Decode(strings.NewReader(normalized))
	if err != nil || !reflect.DeepEqual(original, decoded) {
		t.Fatal("lossless PNG pixels changed", err)
	}
	pkg := root.post("/admin/problems/export", object{"ids": []string{p.ID}})
	alice.call("POST", "/admin/problems/export", object{"ids": []string{p.ID}}, 403)
	root.binary("POST", "/admin/problems/P1001/images", png, 200)
	root.call("DELETE", "/admin/problems/media-example", nil, 200)
	root.binary("POST", "/admin/problems/import", []byte(pkg), 200)
	actual := root.get("/admin/problems/media-example")
	if !strings.Contains(actual, "/api/resources/3") || strings.Contains(actual, "-12 8") {
		t.Fatal(actual)
	}
	saved, err := a.problem(p.ID, true)
	if err != nil || encode(fixturePairs(t, a, saved)) != encode(p.Tests) {
		t.Fatalf("test data roundtrip: %v", err)
	}
	if got := alice.get("/resources/3"); got != normalized {
		t.Fatal("image content changed")
	}
}

func TestLegacySpecialJudgePrograms(t *testing.T) {
	old := legacyProblem{SpjCode: "int main(){}", SpjLanguage: "cpp17", InteractorCode: "print(42)", InteractorLanguage: "python3"}
	spj, err := legacyJudgeProgram(old, "spj")
	if err != nil || spj.Language != "cpp" || spj.TimeLimit != 2000 {
		t.Fatalf("%+v %v", spj, err)
	}
	inter, err := legacyJudgeProgram(old, "interactive")
	if err != nil || inter.Language != "python" || inter.TimeLimit != 5000 {
		t.Fatalf("%+v %v", inter, err)
	}
	old.SpjProtocol = "unsupported-format"
	if _, err = legacyJudgeProgram(old, "spj"); err == nil {
		t.Fatal("accepted an unknown protocol")
	}
}
