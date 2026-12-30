package similarity

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"slices"
	"strconv"
	"strings"
)

var errReport = errors.New("查重报告缺失、超限、格式不兼容或配对校验失败")

// Never extract paths, sources, logs or HTML. Only decode expected JSON records.
type entries map[string]*zip.File

func openReport(data []byte) (entries, error) {
	if len(data) > maxArchive {
		return nil, errReport
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) > 1024 {
		return nil, errReport
	}
	files := entries{}
	var total uint64
	for _, f := range z.File {
		name := strings.TrimSuffix(f.Name, "/")
		if !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") || files[name] != nil || f.UncompressedSize64 > 4<<20 {
			return nil, errReport
		}
		total += f.UncompressedSize64
		if total > 32<<20 {
			return nil, errReport
		}
		files[name] = f
	}
	return files, nil
}

func (files entries) decode(name string, out any) bool {
	f := files[name]
	if f == nil {
		return false
	}
	r, err := f.Open()
	if err != nil {
		return false
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
	return err == nil && len(data) == int(f.UncompressedSize64) && json.Unmarshal(data, out) == nil
}

type info struct {
	Version           struct{ Major, Minor, Patch int }
	TotalComparisons  int
	FailedSubmissions []struct{ SubmissionID, SubmissionState string }
}

type mappings struct {
	SubmissionIDs                     map[string]string
	SubmissionIDsToComparisonFileName map[string]map[string]string
}

type scores struct{ AVG, MAX *float64 }
type top struct {
	FirstSubmission, SecondSubmission string
	Similarities                      scores
}
type position struct{ Line int }
type comparison struct {
	FirstSubmissionID, SecondSubmissionID string
	FirstSimilarity, SecondSimilarity     *float64
	Similarities                          scores
	Matches                               []struct {
		FirstFileName, SecondFileName                        string
		StartInFirst, EndInFirst, StartInSecond, EndInSecond position
	}
}

func key(a, b string) [2]string {
	if a > b {
		return [2]string{b, a}
	}
	return [2]string{a, b}
}

func ratio(n float64) bool { return n >= 0 && n <= 1 }
func (s scores) agrees(p Pair) bool {
	return s.AVG != nil && s.MAX != nil && *s.AVG == p.Avg && *s.MAX == p.Max
}

func (j job) parse(archive, data []byte) (Report, error) {
	files, err := openReport(archive)
	if err != nil || len(data) > maxCSV {
		return Report{}, errReport
	}
	var run info
	var ids mappings
	var index struct {
		FileIndexes map[string]map[string]struct{ TokenCount int }
	}
	var tops []top
	if !files.decode("runInformation.json", &run) || run.Version.Major != 6 || run.Version.Minor != 3 || run.Version.Patch != 0 || run.FailedSubmissions == nil ||
		!files.decode("submissionMappings.json", &ids) || !files.decode("submissionFileIndex.json", &index) || !files.decode("topComparisons.json", &tops) {
		return Report{}, errReport
	}
	ext := extensions[j.language]
	known := map[string]string{}
	lines := map[string]int{}
	for id, src := range j.sources {
		known[id+ext] = id
		lines[id] = 1 + strings.Count(src, "\n") + strings.Count(src, "\r") - strings.Count(src, "\r\n")
	}
	result := Report{Failed: map[string]string{}}
	for _, f := range run.FailedSubmissions {
		id := known[f.SubmissionID]
		if id == "" || result.Failed[id] != "" || f.SubmissionState == "" {
			return Report{}, errReport
		}
		reason := "解析失败"
		if f.SubmissionState == "TOO_SMALL" {
			reason = "代码过短"
		}
		result.Failed[id] = reason
		delete(known, f.SubmissionID)
	}
	n := len(known)
	count := n * (n - 1) / 2
	if n < 2 || len(ids.SubmissionIDs) != n || run.TotalComparisons != count || len(tops) != min(50, count) {
		return Report{}, errReport
	}
	// The pinned version preserves our restricted ASCII filenames as IDs.
	for name := range known {
		if ids.SubmissionIDs[name] != name {
			return Report{}, errReport
		}
	}
	validFile := func(name, path string) bool {
		return strings.ReplaceAll(path, "\\", "/") == name+"/"+name
	}
	for id, byName := range index.FileIndexes {
		if known[id] == "" || len(byName) != 1 {
			return Report{}, errReport
		}
		for path, file := range byName {
			if !validFile(id, path) || file.TokenCount <= 0 {
				return Report{}, errReport
			}
		}
	}
	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	header, err := reader.Read()
	if err != nil || !slices.Equal(header, []string{"submissionName1", "submissionName2", "averageSimilarity", "maxSimilarity"}) {
		return Report{}, errReport
	}
	pairs := make(map[[2]string]int, count)
	result.Pairs = make([]Pair, 0, count)
	for i := 0; i < count; i++ {
		row, err := reader.Read()
		if err != nil {
			return Report{}, errReport
		}
		a, b := known[row[0]], known[row[1]]
		k := key(a, b)
		if _, ok := pairs[k]; ok || a == "" || b == "" || a == b {
			return Report{}, errReport
		}
		avg, e1 := strconv.ParseFloat(row[2], 64)
		mx, e2 := strconv.ParseFloat(row[3], 64)
		if e1 != nil || e2 != nil || !ratio(avg) || !ratio(mx) || avg > mx+1e-12 {
			return Report{}, errReport
		}
		pairs[k] = i
		result.Pairs = append(result.Pairs, Pair{A: k[0], B: k[1], Avg: avg, Max: mx})
	}
	if _, err := reader.Read(); err != io.EOF {
		return Report{}, errReport
	}
	details := 0
	for name := range files {
		if strings.HasPrefix(name, "comparisons/") {
			details++
		}
	}
	if details != len(tops) {
		return Report{}, errReport
	}
	for _, t := range tops {
		a, b := t.FirstSubmission, t.SecondSubmission
		i, ok := pairs[key(known[a], known[b])]
		name := ids.SubmissionIDsToComparisonFileName[a][b]
		if !ok || name == "" || strings.Contains(name, "/") || ids.SubmissionIDsToComparisonFileName[b][a] != name {
			return Report{}, errReport
		}
		p := &result.Pairs[i]
		var d comparison
		if p.Matches != nil || !t.Similarities.agrees(*p) || !files.decode("comparisons/"+name, &d) || !d.Similarities.agrees(*p) ||
			d.FirstSubmissionID != a || d.SecondSubmissionID != b || d.FirstSimilarity == nil || d.SecondSimilarity == nil ||
			!ratio(*d.FirstSimilarity) || !ratio(*d.SecondSimilarity) || math.Abs(math.Max(*d.FirstSimilarity, *d.SecondSimilarity)-p.Max) > 1e-10 ||
			d.Matches == nil || len(d.Matches) > 10000 || (len(d.Matches) == 0) != (p.Max == 0) {
			return Report{}, errReport
		}
		flip := known[a] != p.A
		p.First, p.Second = *d.FirstSimilarity, *d.SecondSimilarity
		if flip {
			p.First, p.Second = p.Second, p.First
		}
		p.Matches = make([]Match, 0, len(d.Matches))
		for _, m := range d.Matches {
			if !validFile(a, m.FirstFileName) || !validFile(b, m.SecondFileName) || index.FileIndexes[a][m.FirstFileName].TokenCount == 0 || index.FileIndexes[b][m.SecondFileName].TokenCount == 0 {
				return Report{}, errReport
			}
			span := Match{m.StartInFirst.Line, m.EndInFirst.Line, m.StartInSecond.Line, m.EndInSecond.Line}
			if flip {
				span = Match{span.StartB, span.EndB, span.StartA, span.EndA}
			}
			if span.StartA < 1 || span.EndA < span.StartA || span.EndA > lines[p.A] || span.StartB < 1 || span.EndB < span.StartB || span.EndB > lines[p.B] {
				return Report{}, errReport
			}
			p.Matches = append(p.Matches, span)
		}
	}
	return result, nil
}
