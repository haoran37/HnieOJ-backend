package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTrainingRatingWorkflow(t *testing.T) {
	_, root, alice := testSite(t)
	root.post("/admin/users", object{"username": "bob", "password": "test-only-123"})
	bob := &client{t, alice.h, ""}
	bob.login("bob")
	anon := &client{t, alice.h, ""}

	now := time.Now().Unix()
	root.post("/admin/activities", object{
		"kind": "training", "title": "评分测试题单", "rule": "ACM",
		"public": true, "teamSize": 1, "items": []string{"P1001"},
	})
	root.post("/admin/activities", object{
		"kind": "contest", "title": "不可评分比赛", "rule": "ACM",
		"start": now - 60, "end": now + 3600,
		"public": true, "teamSize": 1, "items": []string{"P1001"},
	})

	type ratingResp struct {
		Rating      float64 `json:"rating"`
		RatingCount int     `json:"ratingCount"`
		MyRating    float64 `json:"myRating"`
	}
	checkRating := func(raw string, wantRating float64, wantCount int, wantMine float64) {
		t.Helper()
		var got ratingResp
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			t.Fatalf("decode rating response %s: %v", raw, err)
		}
		if got.Rating != wantRating || got.RatingCount != wantCount || got.MyRating != wantMine {
			t.Fatalf("got %+v, want rating=%v count=%d mine=%v", got, wantRating, wantCount, wantMine)
		}
	}

	// Initial state in list and detail
	var listRes struct {
		Rows []ratingResp `json:"rows"`
	}
	if err := json.Unmarshal([]byte(alice.get("/activities?kind=training&paged=1")), &listRes); err != nil {
		t.Fatal(err)
	}
	if len(listRes.Rows) != 1 || listRes.Rows[0].Rating != 0 || listRes.Rows[0].RatingCount != 0 || listRes.Rows[0].MyRating != 0 {
		t.Fatalf("unexpected initial list ratings: %+v", listRes.Rows)
	}
	var detailRes struct {
		Activity ratingResp `json:"activity"`
	}
	if err := json.Unmarshal([]byte(alice.get("/activities/1")), &detailRes); err != nil {
		t.Fatal(err)
	}
	if detailRes.Activity.Rating != 0 || detailRes.Activity.RatingCount != 0 || detailRes.Activity.MyRating != 0 {
		t.Fatalf("unexpected initial detail rating: %+v", detailRes.Activity)
	}

	// Unauthenticated and invalid targets / values
	anon.call("POST", "/activities/1/rating", object{"rating": 4}, 401)
	alice.call("POST", "/activities/2/rating", object{"rating": 4}, 400)
	for _, invalid := range []float64{0.3, 5.5, -1} {
		alice.call("POST", "/activities/1/rating", object{"rating": invalid}, 400)
	}

	// Rate, update, second user rates -> average (3.5 + 5.0) / 2 = 4.25 -> round 1 decimal = 4.3
	checkRating(alice.post("/activities/1/rating", object{"rating": 4.5}), 4.5, 1, 4.5)
	checkRating(alice.post("/activities/1/rating", object{"rating": 3.5}), 3.5, 1, 3.5)
	checkRating(bob.post("/activities/1/rating", object{"rating": 5.0}), 4.3, 2, 5.0)

	if err := json.Unmarshal([]byte(alice.get("/activities/1")), &detailRes); err != nil {
		t.Fatal(err)
	}
	if detailRes.Activity.Rating != 4.3 || detailRes.Activity.RatingCount != 2 || detailRes.Activity.MyRating != 3.5 {
		t.Fatalf("unexpected alice detail rating: %+v", detailRes.Activity)
	}

	// Clear alice's rating -> only bob's 5.0 remains
	checkRating(alice.post("/activities/1/rating", object{"rating": 0}), 5.0, 1, 0)
}
