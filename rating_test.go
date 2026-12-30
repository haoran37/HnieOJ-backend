package main

import (
	"math"
	"strconv"
	"testing"
)

func TestRatingPractice(t *testing.T) {
	if initialRating().display() != nil || practice(map[int]int{2000: 7}) <= practice(map[int]int{1200: 100}) || practice(map[int]int{2000: 10}) != 1500 || practice(map[int]int{2600: 87}) >= 2400 || practice(map[int]int{2600: 88}) < 2400 || math.Abs(practice(map[int]int{2800: 1})-700) > 1e-9 {
		t.Fatal("practice")
	}
	s := initialRating()
	for i := range 10 {
		s.solve(strconv.Itoa(i), 2000, ratingAC{})
	}
	s.C = 1440
	s.M = 800
	s.update(performance{S: 700, Q: 1})
	if s.C != 1200 || s.H != 30 {
		t.Fatal(s)
	}
	s.solve("10", 2000, ratingAC{})
	if s.solve("10", 2000, ratingAC{}) || s.value() != 1532.5 || s.display() != 1532 {
		t.Fatal(s)
	}
}
func TestRatingContest(t *testing.T) {
	for _, oi := range []bool{true, false} {
		a := map[int64]*ratingState{1: initialRating(), 2: initialRating(), 3: initialRating()}
		if settle([]ratingRow{{1, 1, 23}, {2, 1, 35}}, oi, a) != nil || a[1].K != 0 {
			t.Fatal("ties")
		}
		r := settle([]ratingRow{{1, 2, 23}, {2, 2, 35}, {3, 0, 0}}, oi, a)
		for i, p := range r {
			y := map[int64]float64{1: 1, 2: .5, 3: 0}[i]
			if oi && i != 3 {
				y = .75
			}
			if p.Y != y || math.Abs(p.D-2./3) > 1e-9 || math.Abs(3/(1+math.Pow(10, (1500-p.S)/400))-2*y-.5) > 1e-9 {
				t.Fatal(p)
			}
		}
		for range 40 {
			settle([]ratingRow{{1, 2, 0}, {2, 0, 0}}, oi, a)
		}
		if a[1].W != 6 || a[2].H > 80 || a[3].display() != 600 {
			t.Fatal(a)
		}
	}
}
