package main

import "testing"

func TestContributionQuota(t *testing.T) {
	for _, tc := range []struct{ readers, days, posts, want int }{
		{1, 1, 2, 2}, {1, 4, 1, 3}, {50, 1, 1, 20}, {1, 30, 10, 3}, {4, 30, 1, 12}, {30, 30, 1, 60},
	} {
		var b contributionBook
		for day := range tc.days {
			for reader := range tc.readers {
				for range tc.posts {
					b.add(recognitionDay{int64(reader), string(rune('a' + day))}, true)
				}
			}
		}
		total := 0
		for _, n := range b.scores() {
			total += n
		}
		if total != tc.want {
			t.Fatalf("%+v: got %d", tc, total)
		}
	}
	for withdrawn := 0; withdrawn <= 3; withdrawn++ {
		var b contributionBook
		for day, n := range []int{3, 2, 1} {
			for i := range n {
				b.add(recognitionDay{1, string(rune('a' + day))}, day != 0 || i >= withdrawn)
			}
		}
		s := b.scores()
		if s["a"] != min(2, 3-withdrawn) || s["b"] != 1 || s["c"] != 0 {
			t.Fatal(s)
		}
	}
}
