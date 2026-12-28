package main

import (
	"database/sql"
	"runtime"
	"sync"
	"time"
)

// Retries have no persisted enqueue timestamp. Track only the current attempt,
// so a rejudge or a subsequent retry never inherits the previous wait.
type observedAttempt struct{ id, revision, attempts int64 }

var pendingObservations struct {
	sync.Mutex
	db    *sql.DB
	since map[observedAttempt]int64
}

func dashboardQueue(db *sql.DB) (object, error) {
	pendingObservations.Lock()
	defer pendingObservations.Unlock()
	rows, err := db.Query(`SELECT s.id,s.revision,s.attempts,s.status,
 CASE WHEN s.revision=0 THEN s.created ELSE
 (SELECT r.created FROM rejudge_items i JOIN rejudges r ON r.id=i.task
 WHERE i.submission=s.id AND i.revision=s.revision ORDER BY i.task DESC LIMIT 1) END
 FROM submissions s WHERE s.status IN ('Pending','Running','Compiling')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().Unix()
	next := make(map[observedAttempt]int64)
	var waiting, running int
	var longest int64
	for rows.Next() {
		var key observedAttempt
		var status string
		var start sql.NullInt64
		if err := rows.Scan(&key.id, &key.revision, &key.attempts, &status, &start); err != nil {
			return nil, err
		}
		if status != "Pending" {
			running++
			continue
		}
		waiting++
		since := start.Int64
		if key.attempts > 0 || since <= 0 {
			since = now
			if pendingObservations.db == db {
				if previous, ok := pendingObservations.since[key]; ok {
					since = previous
				}
			}
			next[key] = since
		}
		longest = max(longest, now-since)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	pendingObservations.db, pendingObservations.since = db, next
	return object{"waiting": waiting, "running": running, "longestSeconds": longest, "lowerBound": len(next) > 0}, nil
}

func dashboardOperations(q *request) (object, error) {
	var registration, profile, award int
	err := q.db.QueryRow(`SELECT (SELECT count(*) FROM registrations WHERE state='pending'),
 count(*) FILTER(WHERE kind='class'),count(*) FILTER(WHERE kind='award')
 FROM requests WHERE state='pending'`).Scan(&registration, &profile, &award)
	if err != nil {
		return nil, err
	}
	queue, err := dashboardQueue(q.db)
	if err != nil {
		return nil, err
	}
	version := q.judge.Probe(q.Context())
	return object{
		"judge":   object{"reachable": version != "", "version": version},
		"queue":   queue,
		"reviews": object{"registration": registration, "profile": profile, "award": award},
		"server":  dashboardServer(),
	}, nil
}

func dashboardStatus(q *request, today int64) (object, error) {
	queue, err := dashboardQueue(q.db)
	if err != nil {
		return nil, err
	}
	var failures, completed int
	if err = q.db.QueryRow("SELECT count(*), count(*) FILTER(WHERE status='System Error')"+finishedRuns+" AND coalesce(nullif(judged,0),created)>=?", today).Scan(&completed, &failures); err != nil {
		return nil, err
	}
	recent, err := list(q.db, func(s scanner) (object, error) {
		var id, at int64
		var problem, language string
		err := s.Scan(&id, &problem, &language, &at)
		return object{"id": id, "problem": problem, "language": language, "at": at}, err
	}, `SELECT id,problem,language,coalesce(nullif(judged,0),created) AS finished
 FROM submissions WHERE status='System Error' ORDER BY finished DESC,id DESC LIMIT 8`)
	if err != nil {
		return nil, err
	}
	storage := dashboardStorage(q.db)
	version, _ := q.judge.Status(q.Context())["running"].(string)
	return object{"queue": queue, "reachable": version != "", "version": version, "completed": completed, "failures": failures, "recent": recent, "storage": storage, "server": dashboardServer(), "updatedAt": time.Now().Unix()}, nil
}

func dashboardStorage(db *sql.DB) object {
	storage := object{}
	var images, tests int64
	var migrated bool
	if db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='image_files')").Scan(&migrated) == nil {
		stmt := `SELECT (SELECT coalesce(sum(length(data)),0) FROM resources WHERE kind='image')
			+ (SELECT coalesce(sum(length(data)),0) FROM avatars)`
		if migrated {
			stmt = "SELECT coalesce(sum(n),0) FROM (SELECT max(stored_bytes) n FROM image_files GROUP BY key)"
		}
		if db.QueryRow(stmt).Scan(&images) == nil {
			storage["images"] = images
		}
	}
	// Sum the active inputs and outputs, excluding manifests and drafts.
	if db.QueryRow(`SELECT coalesce(sum(CASE WHEN json_type(p.tests)='array'
		THEN octet_length(j.value->>'input')+octet_length(j.value->>'output')
		ELSE (j.value->>'inputSize')+(j.value->>'outputSize') END),0)
		FROM problems p,json_each(p.tests,CASE WHEN json_type(p.tests)='array' THEN '$' ELSE '$.pairs' END) j`).Scan(&tests) == nil {
		storage["tests"] = tests
	}
	return storage
}

func dashboardServer() object {
	metrics := object{"platform": runtime.GOOS}
	collectDashboardMetrics(metrics)
	metrics["sampledAt"] = time.Now().Unix()
	return metrics
}
