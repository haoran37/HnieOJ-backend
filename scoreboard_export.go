package main

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
)

type scoreboardColumn struct{ id, label string }

func exportScoreboard(q *request) (any, error) {
	format := q.PathValue("format")
	if format != "csv" && format != "xlsx" {
		return nil, missing
	}
	if err := q.limit("scoreboard-export", 8); err != nil {
		return nil, err
	}
	v, err := q.activity(q.id())
	if err != nil {
		return nil, err
	}
	homework := v.Kind == "homework"
	if (!homework && v.Kind != "contest") || v.Scope == "EXTERNAL" {
		return nil, missing
	}
	now := time.Now().Unix()
	staffView, err := q.canPreviewActivity(v)
	if err != nil {
		return nil, err
	}
	if !staffView && (homework || !v.allowed(q.user) || v.RankPrivate || now < v.Start) {
		return nil, denied
	}
	board, err := q.scoreboard(v, now, staffView)
	if err != nil {
		return nil, err
	}
	columns, err := list(q.db, func(s scanner) (scoreboardColumn, error) {
		var c scoreboardColumn
		err := s.Scan(&c.id, &c.label)
		return c, err
	}, "SELECT problem,display_id FROM items WHERE activity=? ORDER BY position", v.ID)
	if err != nil {
		return nil, err
	}
	if len(board)*(len(columns)+5) > 500000 {
		return nil, bad("榜单较大，请从站内查看")
	}
	scoreHeader := "罚时（分钟）"
	if v.Rule == "OI" {
		scoreHeader = "总分"
	}
	header := []string{"名次", "选手或队伍", "通过题数", scoreHeader}
	if homework {
		header = []string{"名次", "姓名", "学号", "通过题数", scoreHeader}
	}
	for i, c := range columns {
		label := c.label
		if label == "" {
			label = scoreboardLabel(i)
		}
		header = append(header, label)
	}
	records := make([][]string, 0, len(board)+1)
	records = append(records, header)
	for index, row := range board {
		score := row.Penalty
		if v.Rule == "OI" {
			score = row.Score
		}
		line := []string{strconv.Itoa(index + 1), row.Name, strconv.Itoa(len(row.Solved)), strconv.Itoa(score)}
		if homework {
			line = []string{line[0], row.StudentName, row.Username, line[2], line[3]}
		}
		for _, c := range columns {
			text := ""
			if result, ok := row.Results[c.id]; ok {
				switch {
				case v.Rule == "OI":
					text = strconv.Itoa(result)
				case row.Solved[c.id]:
					text = fmt.Sprintf("AC %ds (-%d)", row.Times[c.id], row.Wrong[c.id])
				default:
					text = fmt.Sprintf("WA %d", row.Wrong[c.id])
				}
			}
			line = append(line, text)
		}
		records = append(records, line)
	}
	name := fmt.Sprintf("%s-%d-scoreboard.%s", v.Kind, v.ID, format)
	if format == "csv" {
		var out bytes.Buffer
		out.WriteString("\xef\xbb\xbf")
		writer := csv.NewWriter(&out)
		writer.UseCRLF = true
		for _, row := range records {
			for i, value := range row {
				row[i] = csvText(value)
			}
			if err := writer.Write(row); err != nil {
				return nil, err
			}
		}
		writer.Flush()
		return attachment{"text/csv; charset=utf-8", name, out.Bytes()}, writer.Error()
	}
	workbook := excelize.NewFile()
	defer workbook.Close()
	for i, row := range records {
		if err := workbook.SetSheetRow("Sheet1", "A"+strconv.Itoa(i+1), &row); err != nil {
			return nil, err
		}
	}
	data, err := workbook.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return attachment{spreadsheetMime, name, data.Bytes()}, nil
}

func csvText(value string) string {
	safe := strings.TrimSpace(value)
	if strings.HasPrefix(value, "\t") || strings.HasPrefix(value, "\r") || strings.HasPrefix(value, "\n") ||
		safe != "" && strings.ContainsRune("=+-@＝＋－＠", []rune(safe)[0]) {
		return "'" + value
	}
	return value
}

func scoreboardLabel(index int) string {
	label := ""
	for n := index + 1; n > 0; n = (n - 1) / 26 {
		label = string(rune('A'+(n-1)%26)) + label
	}
	return label
}
