package main

import (
	"math"
	"slices"
	"sort"
)

type ratingContest struct {
	ID, End   int64
	Rated, OI bool
	Rows      []ratingRow
	AC        []ratingAC
}
type ratingRow struct {
	UID            int64
	Score, Penalty int
}
type ratingAC struct {
	UID, Submission, Created int64
	Problem                  string
}

type ratingState struct {
	P, H, C, M, W, E, Peak float64
	K                      int
	Solved                 map[string]ratingAC
	Counts                 map[int]int
}

func initialRating() *ratingState {
	return &ratingState{P: 600, C: 1500, M: 1500, W: 1, E: 600, Solved: map[string]ratingAC{}, Counts: map[int]int{}}
}
func (s *ratingState) value() float64 { return max(s.P-s.H, s.E) }
func (s *ratingState) display() any {
	if s.K == 0 && len(s.Solved) == 0 {
		return nil
	}
	return int(math.Floor(s.value()))
}
func practice(counts map[int]int) float64 {
	levels := []int{2000}
	n := 0
	for d, c := range counts {
		if d != 2000 {
			levels = append(levels, d)
		}
		n += c
	}
	slices.Sort(levels)
	p, prev := 600., 600
	for _, d := range levels {
		f := 90 * float64(n) / 1400
		if d > 2000 {
			f = 1 - math.Pow(79./80, float64(n))
		} else if n > 10 {
			f = 1 - 5./14*math.Pow(.9, float64(n-10))
		}
		p += float64(d-prev) * f
		prev = d
		n -= counts[d]
	}
	return p
}
func (s *ratingState) solve(family string, d int, ac ratingAC) bool {
	if _, ok := s.Solved[family]; ok {
		return false
	}
	s.Solved[family] = ac
	s.Counts[d]++
	p := practice(s.Counts)
	g := p - s.P
	s.H = max(0, s.H-min(g/4, max(0, 100-g)))
	s.P = p
	return true
}

type performance struct {
	D, Q, Y, S, Prior, Delta float64
	Row                      ratingRow
	Ties                     int
}

func (s *ratingState) update(r performance) {
	s.M += r.Q * (r.S - s.M) / (s.W + r.Q)
	s.W = min(6, s.W+r.Q)
	b := 80.
	if s.K < 3 {
		b = 240
	}
	c := min(s.C+b, max(s.C-b, s.M))
	c = min(max(s.C, r.S), max(min(s.C, r.S), c))
	d := c - s.C
	s.C = c
	s.K++
	s.E = max(600, min(c, s.E+min(400, 600*r.Y, r.Q*max(0, r.S-s.E))))
	if d >= 0 {
		s.H = max(0, s.H-d/4)
	} else {
		s.H = max(s.H, min(80, s.H+min(30, -d/4), max(0, s.P-c)/4))
	}
}

// All performances use the same frozen field. Cache the inverse by official rank.
func settle(field []ratingRow, oi bool, states map[int64]*ratingState) map[int64]performance {
	n := len(field)
	if n < 2 {
		return nil
	}
	rows := slices.Clone(field)
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if !oi && a.Penalty != b.Penalty {
			return a.Penalty < b.Penalty
		}
		return a.UID < b.UID
	})
	if rows[0].Score == rows[n-1].Score {
		return nil
	}
	groups := map[int]int{}
	same := 0.
	lo, hi := 1500., 1500.
	prior := make([]float64, n)
	for i, v := range rows {
		same += 2 * float64(groups[v.Score])
		groups[v.Score]++
		prior[i] = states[v.UID].C
		lo = min(lo, prior[i])
		hi = max(hi, prior[i])
	}
	size := float64(n)
	d := 1 - same/(size*(size-1))
	q := min(1, d*math.Sqrt((size-1)/(size+39)*89/49))
	results := map[int64]performance{}
	for i := 0; i < n; {
		j := i + 1
		for j < n && rows[j].Score == rows[i].Score && (oi || rows[j].Penalty == rows[i].Penalty) {
			j++
		}
		target := float64(n-j) + float64(j-i)/2
		l, h := lo-6000, hi+6000
		for range 55 {
			mid := (l + h) / 2
			sum := 0.
			for _, c := range prior {
				sum += 1 / (1 + math.Exp((c-mid)*math.Ln10/400))
			}
			if sum < target {
				l = mid
			} else {
				h = mid
			}
		}
		for k := i; k < j; k++ {
			v := rows[k]
			r := performance{D: d, Q: q, Y: (target - .5) / (size - 1), S: (l + h) / 2, Prior: prior[k], Row: v, Ties: j - i}
			s := states[v.UID]
			s.update(r)
			r.Delta = s.C - r.Prior
			results[v.UID] = r
		}
		i = j
	}
	return results
}
