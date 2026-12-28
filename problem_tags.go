package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

type tagGroup struct {
	Title string   `json:"title"`
	Tags  []string `json:"tags"`
}

func readTagGroups(db queryRower) ([]tagGroup, error) {
	var raw string
	err := db.QueryRow("SELECT value FROM settings WHERE key='tag-groups'").Scan(&raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return []tagGroup{}, nil
	case err != nil:
		return nil, err
	}
	var groups []tagGroup
	if err := json.Unmarshal([]byte(raw), &groups); err != nil {
		return nil, err
	}
	return groups, nil
}

func usedProblemTags(db queryRower, private bool) ([]string, error) {
	var data string
	err := db.QueryRow(`SELECT json_group_array(tag ORDER BY tag) FROM (
 SELECT DISTINCT j.value AS tag FROM problems p,json_each(p.tags) j WHERE p.public OR ?
 )`, private).Scan(&data)
	if err != nil {
		return nil, err
	}
	var tags []string
	err = json.Unmarshal([]byte(data), &tags)
	return tags, err
}

func listTagGroups(q *request, manage bool) (any, error) {
	configured, err := readTagGroups(q.db)
	if err != nil {
		return nil, err
	}
	used, err := usedProblemTags(q.db, manage)
	if err != nil {
		return nil, err
	}
	groups := []tagGroup{}
	available := make(map[string]bool, len(used))
	for _, name := range used {
		available[name] = true
	}
	shown := map[string]bool{}
	for _, group := range configured {
		visible := tagGroup{Title: group.Title, Tags: []string{}}
		for _, name := range group.Tags {
			if (manage || available[name]) && !shown[name] {
				visible.Tags = append(visible.Tags, name)
				shown[name] = true
			}
		}
		if manage || len(visible.Tags) > 0 {
			groups = append(groups, visible)
		}
	}
	if manage {
		var other []string
		for _, name := range used {
			if !shown[name] {
				other = append(other, name)
			}
		}
		if len(other) > 0 {
			i := slices.IndexFunc(groups, func(g tagGroup) bool { return g.Title == "未分类" })
			if i < 0 {
				groups = append(groups, tagGroup{Title: "未分类", Tags: other})
			} else {
				groups[i].Tags = append(groups[i].Tags, other...)
			}
		}
	}
	return groups, nil
}

func saveTagGroups(q *request) (any, error) {
	var groups []tagGroup
	if err := q.read(&groups); err != nil {
		return nil, err
	}
	if groups == nil || len(groups) > 200 {
		return nil, bad("请提供不超过 200 个标签分类")
	}
	titles, names := map[string]bool{}, map[string]bool{}
	for i := range groups {
		group := &groups[i]
		group.Title = strings.TrimSpace(group.Title)
		if group.Title == "" || len(group.Title) > 120 || len(group.Tags) > 500 || titles[group.Title] {
			return nil, bad("请检查分类名称、重名和标签数量")
		}
		titles[group.Title] = true
		if group.Tags == nil {
			group.Tags = []string{}
		}
		for j, tag := range group.Tags {
			tag = strings.TrimSpace(tag)
			if tag == "" || len(tag) > 60 || names[tag] {
				return nil, bad("请检查空白、过长或重复的标签：" + tag)
			}
			group.Tags[j] = tag
			names[tag] = true
		}
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		current, err := readTagGroups(tx)
		if err != nil {
			return err
		}
		used, err := usedProblemTags(tx, true)
		if err != nil {
			return err
		}
		inUse := make(map[string]bool, len(used))
		for _, name := range used {
			inUse[name] = true
		}
		for _, group := range current {
			for _, name := range group.Tags {
				if !names[name] && inUse[name] {
					return bad("已有题目使用该标签，不能从配置中移除：" + name)
				}
			}
		}
		if _, err := tx.Exec("INSERT OR REPLACE INTO settings VALUES('tag-groups',?)", encode(groups)); err != nil {
			return err
		}
		return audit(tx, q.user, "problem.tags.configure", object{"groups": len(groups), "tags": len(names)})
	})
}

func renameProblemTag(q *request) (any, error) {
	var in struct{ From, To string }
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.To = strings.TrimSpace(in.To)
	if strings.TrimSpace(in.From) == "" || in.To == "" || in.From == in.To || len(in.To) > 60 {
		return nil, bad("请检查原标签与新名称")
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		groups, err := readTagGroups(tx)
		if err != nil {
			return err
		}
		used, err := usedProblemTags(tx, true)
		if err != nil {
			return err
		}
		if slices.Contains(used, in.To) {
			return bad("新标签已存在")
		}
		found := slices.Contains(used, in.From)
		for i := range groups {
			for j, tag := range groups[i].Tags {
				if tag == in.To {
					return bad("新标签已存在")
				}
				if tag == in.From {
					groups[i].Tags[j] = in.To
					found = true
				}
			}
		}
		if !found {
			return missing
		}
		res, err := tx.Exec(`UPDATE problems SET tags=(
 SELECT json_group_array(CASE WHEN value=?1 THEN ?2 ELSE value END ORDER BY key) FROM json_each(problems.tags)
 ),updated=unixepoch() WHERE EXISTS(SELECT 1 FROM json_each(problems.tags) WHERE value=?1)`, in.From, in.To)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR REPLACE INTO settings VALUES('tag-groups',?)", encode(groups)); err != nil {
			return err
		}
		return audit(tx, q.user, "problem.tags.rename", object{"from": in.From, "to": in.To, "problems": count})
	})
}

func problemTagRoutes(add registrar) {
	add("GET /api/tags", guest, func(q *request) (any, error) { return usedProblemTags(q.db, false) })
	add("GET /api/tag-groups", guest, func(q *request) (any, error) { return listTagGroups(q, false) })
	add("GET /api/admin/tag-groups", teacher, func(q *request) (any, error) { return listTagGroups(q, true) })
	add("PUT /api/admin/tag-groups", teacher, saveTagGroups)
	add("PUT /api/admin/tag-groups/rename", teacher, renameProblemTag)
}
