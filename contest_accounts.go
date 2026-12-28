package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/xuri/excelize/v2"
)

const readablePasswordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghjkmnpqrstuvwxyz23456789"
const contestUsernameAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func randomFromAlphabet(alphabet string, length int) (string, error) {
	maxVal := big.NewInt(int64(len(alphabet)))
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, maxVal)
		if err != nil {
			return "", err
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}

func randomReadablePassword(length int) (string, error) {
	if length < 8 {
		length = 10
	}
	return randomFromAlphabet(readablePasswordAlphabet, length)
}

func generateUniqueContestUsername(tx *sql.Tx, contestID int64, accountType string, used map[string]bool) (string, error) {
	prefix := "cp"
	if accountType == "team" {
		prefix = "ct"
	}
	for attempt := 0; attempt < 32; attempt++ {
		suffix, err := randomFromAlphabet(contestUsernameAlphabet, 6)
		if err != nil {
			return "", err
		}
		candidate := fmt.Sprintf("%s%d_%s", prefix, contestID, suffix)
		lower := strings.ToLower(candidate)
		if used != nil && used[lower] {
			continue
		}
		var exists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE lower(username)=lower(?))", candidate).Scan(&exists); err != nil {
			return "", err
		}
		if exists {
			continue
		}
		if used != nil {
			used[lower] = true
		}
		return candidate, nil
	}
	return "", errors.New("生成唯一比赛账号失败，请重试")
}

type batchGenerateInput struct {
	AccountType   string   `json:"accountType"`
	StartNumber   int      `json:"startNumber"`
	Count         int      `json:"count"`
	Digits        int      `json:"digits"`
	NamePrefix    string   `json:"namePrefix"`
	CustomNames   []string `json:"customNames"`
	PasswordMode  string   `json:"passwordMode"`
	FixedPassword string   `json:"fixedPassword"`
	ResetRequired bool     `json:"resetRequired"`
	ContestID     int64    `json:"contestId"`
	IPRestricted  bool     `json:"ipRestricted"`
	IPs           []string `json:"ips"`
	BatchTag      string   `json:"batchTag"`
}

type generatedAccount struct {
	UID          int64             `json:"uid"`
	Username     string            `json:"username"`
	Name         string            `json:"name"`
	Password     string            `json:"password"`
	AccountType  string            `json:"accountType"`
	Type         string            `json:"type"`
	ContestID    int64             `json:"contestId,omitempty"`
	State        string            `json:"state,omitempty"`
	ContestBatch string            `json:"contestBatch,omitempty"`
	TeamMembers  []teamMemberBrief `json:"teamMembers,omitempty"`
}

func accountTypeLabel(accountType string) string {
	if accountType == "team" {
		return "Team"
	}
	return "Personal"
}

func splitListCell(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		s := strings.TrimSpace(f)
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func contestAccountRoutes(add registrar) {
	add("POST /api/admin/users/batch-generate", teacher, batchGenerateUsers)
	add("POST /api/admin/users/export-credentials", teacher, exportGeneratedCredentials)
	add("GET /api/admin/users/batches", teacher, listAccountBatches)
	add("POST /api/admin/activities/accounts/resolve", teacher, resolveContestAccounts)
	add("POST /api/admin/activities/accounts/resolve-excel", teacher, resolveContestAccountsExcel)
	add("GET /api/admin/contest-accounts/template/{kind}", teacher, contestAccountTemplate)
	add("POST /api/admin/contest-accounts/preview-validate", teacher, previewValidateContestAccounts)
	add("POST /api/admin/contest-accounts/parse-excel", teacher, parseContestAccountsExcelPreview)
	add("POST /api/admin/contests/{id}/accounts/import-excel", teacher, importContestAccountsExcel)
	add("POST /api/admin/contests/{id}/accounts", teacher, createContestAccount)
	add("PUT /api/admin/contests/{id}/accounts/{uid}", teacher, updateContestAccount)
	add("DELETE /api/admin/contests/{id}/accounts/{uid}", teacher, deleteContestAccount)
}

func contestAccountTemplate(q *request) (any, error) {
	kind := strings.ToLower(strings.TrimSpace(q.PathValue("kind")))
	var headers []string
	var sample []string
	var filename string
	switch kind {
	case "personal":
		headers = []string{"name", "password", "ips"}
		sample = []string{"选手001", "", ""}
		filename = "personal-contest-accounts-template.xlsx"
	case "team":
		headers = []string{"name", "password", "members", "ips"}
		sample = []string{"示例队伍001", "", "20240101,20240102", ""}
		filename = "team-contest-accounts-template.xlsx"
	case "site-whitelist":
		headers = []string{"username"}
		sample = []string{"20240101"}
		filename = "site-whitelist-template.xlsx"
	default:
		return nil, missing
	}
	wb := excelize.NewFile()
	defer wb.Close()
	sheet := "Sheet1"
	if err := wb.SetSheetRow(sheet, "A1", &headers); err != nil {
		return nil, err
	}
	if err := wb.SetSheetRow(sheet, "A2", &sample); err != nil {
		return nil, err
	}
	for i := range headers {
		col, _ := excelize.ColumnNumberToName(i + 1)
		_ = wb.SetColWidth(sheet, col, col, 22)
	}
	buf, err := wb.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return attachment{spreadsheetMime, filename, buf.Bytes()}, nil
}

func createContestAccount(q *request) (any, error) {
	contestID := q.id()
	if err := q.limit("contest-create", 10); err != nil {
		return nil, err
	}
	wantType, err := q.contestAccountType(q.db, contestID)
	if err != nil {
		return nil, err
	}
	var in struct {
		Name     string   `json:"name"`
		Password string   `json:"password"`
		Members  []string `json:"members"`
		IPs      []string `json:"ips"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		return nil, bad("请填写有效的显示名称（1 至 80 字节）")
	}
	var ips []string
	ipRestricted := false
	if len(in.IPs) > 0 {
		ips, err = validateIPRules(in.IPs, 200)
		if err != nil {
			return nil, err
		}
		ipRestricted = len(ips) > 0
	}
	encodedIPs := encode(ips)
	if ips == nil {
		encodedIPs = "[]"
	}
	out := object{
		"name":        in.Name,
		"accountType": wantType,
		"type":        accountTypeLabel(wantType),
		"contestId":   contestID,
		"state":       "active",
		"teamMembers": []teamMemberBrief{},
	}
	generated := in.Password == ""
	if generated {
		in.Password, err = randomReadablePassword(10)
		if err != nil {
			return nil, err
		}
		out["initialPassword"] = in.Password
	}
	pw, err := passwordHash(in.Password)
	if err != nil {
		return nil, err
	}
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := q.recheckCreation(tx, contestID, wantType); err != nil {
			return err
		}
		var dupName bool
		if err := tx.QueryRow(
			"SELECT EXISTS(SELECT 1 FROM users WHERE contest_id=? AND lower(name)=lower(?))",
			contestID, in.Name,
		).Scan(&dupName); err != nil {
			return err
		}
		if dupName {
			return problemError{status: 409, msg: "本场比赛中已存在相同显示名称：" + in.Name}
		}
		username, err := generateUniqueContestUsername(tx, contestID, wantType, nil)
		if err != nil {
			return err
		}
		batchTag := fmt.Sprintf("contest-%d-manual", contestID)
		res, err := tx.Exec(
			"INSERT INTO users(username,password,name,role,state,account_type,contest_batch,contest_id) VALUES(?,?,?,'STUDENT','active',?,?,?)",
			username, pw, in.Name, wantType, batchTag, contestID,
		)
		if err != nil {
			return err
		}
		uid, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(
			"INSERT INTO account_details(uid,profile,ips,restricted,reset_required) VALUES(?,'{}',?,?,0)",
			uid, encodedIPs, ipRestricted,
		); err != nil {
			return err
		}
		if wantType == "team" && len(in.Members) > 0 {
			if err := replaceTeamAccountMembers(tx, uid, in.Members); err != nil {
				return err
			}
			membersMap, err := loadTeamMembers(tx, []int64{uid})
			if err != nil {
				return err
			}
			if m := membersMap[uid]; len(m) > 0 {
				out["teamMembers"] = m
			}
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO allowed_users(activity,uid) VALUES(?,?)", contestID, uid); err != nil {
			return err
		}
		out["uid"] = uid
		out["id"] = uid
		out["username"] = username
		out["contestBatch"] = batchTag
		return audit(tx, q.user, "contestAccount.create", object{"contestId": contestID, "uid": uid, "username": username, "name": in.Name, "accountType": wantType})
	})
	return out, err
}

func updateContestAccount(q *request) (any, error) {
	contestID := q.id()
	if err := q.requireContestManager(q.db, contestID); err != nil {
		return nil, err
	}
	uid := number(q.PathValue("uid"))
	if contestID <= 0 || uid <= 0 {
		return nil, missing
	}
	var in struct {
		Name     string   `json:"name"`
		State    string   `json:"state"`
		Password string   `json:"password"`
		Members  []string `json:"members"`
		IPs      []string `json:"ips"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 80 {
		return nil, bad("请填写有效的显示名称")
	}
	if in.State != "" && in.State != "active" && in.State != "disabled" {
		return nil, bad("状态无效")
	}
	var newHash string
	if in.Password != "" {
		var err error
		newHash, err = passwordHash(in.Password)
		if err != nil {
			return nil, err
		}
	}
	var ips []string
	updateIPs := in.IPs != nil
	if updateIPs {
		var err error
		ips, err = validateIPRules(in.IPs, 200)
		if err != nil {
			return nil, err
		}
	}
	var membersOut []teamMemberBrief = []teamMemberBrief{}
	err := transaction(q.db, func(tx *sql.Tx) error {
		if err := q.requireContestManager(tx, contestID); err != nil {
			return err
		}
		var oldHash, oldState, accountType string
		err := tx.QueryRow(
			"SELECT password, state, account_type FROM users WHERE id=? AND contest_id=? AND role='STUDENT'",
			uid, contestID,
		).Scan(&oldHash, &oldState, &accountType)
		if err != nil {
			return err
		}
		var dupName bool
		if err := tx.QueryRow(
			"SELECT EXISTS(SELECT 1 FROM users WHERE contest_id=? AND id<>? AND lower(name)=lower(?))",
			contestID, uid, in.Name,
		).Scan(&dupName); err != nil {
			return err
		}
		if dupName {
			return problemError{status: 409, msg: "本场比赛中已存在相同显示名称：" + in.Name}
		}
		if in.State == "" {
			in.State = oldState
		}
		if in.State == "active" && oldState != "active" {
			var pending bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM contest_account_review WHERE uid=? AND reason='invalid-contest-link')", uid).Scan(&pending); err != nil {
				return err
			}
			if pending {
				return bad("请先核对历史比赛归属")
			}
		}
		h := oldHash
		if newHash != "" {
			h = newHash
		}
		if err := changed(tx.Exec(
			"UPDATE users SET name=?, state=?, password=? WHERE id=? AND contest_id=? AND role='STUDENT'",
			in.Name, in.State, h, uid, contestID,
		)); err != nil {
			return err
		}
		if updateIPs {
			encodedIPs := encode(ips)
			if ips == nil {
				encodedIPs = "[]"
			}
			if _, err := tx.Exec(
				"INSERT INTO account_details(uid,profile,ips,restricted,reset_required) VALUES(?,'{}',?,?,0) ON CONFLICT(uid) DO UPDATE SET ips=excluded.ips, restricted=excluded.restricted",
				uid, encodedIPs, len(ips) > 0,
			); err != nil {
				return err
			}
		}
		if newHash != "" {
			if _, err := tx.Exec("UPDATE account_details SET reset_required=0 WHERE uid=?", uid); err != nil {
				return err
			}
		}
		if updateIPs || newHash != "" || (in.State != oldState && in.State == "disabled") {
			if _, err := tx.Exec("UPDATE sessions SET revoked_reason='kicked' WHERE uid=? AND revoked_reason=''", uid); err != nil {
				return err
			}
		}
		if accountType == "team" {
			if in.Members != nil {
				if err := replaceTeamAccountMembers(tx, uid, in.Members); err != nil {
					return err
				}
			}
			membersMap, err := loadTeamMembers(tx, []int64{uid})
			if err != nil {
				return err
			}
			if m := membersMap[uid]; len(m) > 0 {
				membersOut = m
			}
		}
		if err := validateContestRoster(tx, contestID); err != nil {
			return err
		}
		return audit(tx, q.user, "contestAccount.update", object{"contestId": contestID, "uid": uid, "state": in.State})
	})
	if err != nil {
		return nil, err
	}
	return object{"ok": true, "uid": uid, "name": in.Name, "state": in.State, "teamMembers": membersOut}, nil
}

func deleteContestAccount(q *request) (any, error) {
	contestID := q.id()
	uid := number(q.PathValue("uid"))
	if contestID <= 0 || uid <= 0 {
		return nil, missing
	}
	return nil, transaction(q.db, func(tx *sql.Tx) error {
		if err := q.requireContestManager(tx, contestID); err != nil {
			return err
		}
		var exists bool
		err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND contest_id=? AND role='STUDENT')", uid, contestID).Scan(&exists)
		if err != nil {
			return err
		}
		if !exists {
			return missing
		}
		if err := checkContestReferences(tx, contestID, uid); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM allowed_users WHERE uid=?", uid); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM members WHERE uid=?", uid); err != nil {
			return err
		}
		if err := changed(tx.Exec("DELETE FROM users WHERE id=? AND contest_id=? AND role='STUDENT'", uid, contestID)); err != nil {
			return err
		}
		if err := validateContestRoster(tx, contestID); err != nil {
			return err
		}
		return audit(tx, q.user, "contestAccount.delete", object{"contestId": contestID, "uid": uid})
	})
}

func listAccountBatches(q *request) (any, error) {
	return list(q.db, func(s scanner) (string, error) {
		var batch string
		err := s.Scan(&batch)
		return batch, err
	}, "SELECT DISTINCT contest_batch FROM users u JOIN activities a ON a.id=u.contest_id WHERE contest_batch<>'' AND (? OR a.author=?) ORDER BY contest_batch DESC LIMIT 100", q.user.level() >= admin, q.user.Username)
}

var contestHashSlots = make(chan struct{}, min(8, runtime.GOMAXPROCS(0)))

func hashPasswordsConcurrently(ctx context.Context, passwords []string) ([]string, error) {
	hashes := make([]string, len(passwords))
	if len(passwords) == 0 {
		return hashes, nil
	}
	workers := min(max(1, runtime.GOMAXPROCS(0)), 8, len(passwords))
	jobs := make(chan int, len(passwords))
	for i := range passwords {
		jobs <- i
	}
	close(jobs)
	var hashErr error
	var errOnce sync.Once
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				select {
				case <-ctx.Done():
					return
				case contestHashSlots <- struct{}{}:
				}
				if ctx.Err() != nil {
					<-contestHashSlots
					return
				}
				h, e := passwordHash(passwords[idx])
				<-contestHashSlots
				if e != nil {
					errOnce.Do(func() { hashErr = e })
					return
				}
				hashes[idx] = h
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return hashes, hashErr
}

func batchGenerateUsers(q *request) (any, error) {
	if err := q.limit("contest-create", 10); err != nil {
		return nil, err
	}
	var in batchGenerateInput
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if in.ContestID <= 0 {
		return nil, bad("比赛专用账号必须依托具体比赛生成，请先保存比赛草稿后再操作")
	}
	wantType, err := q.contestAccountType(q.db, in.ContestID)
	if err != nil {
		return nil, err
	}
	accountType := wantType
	if strings.TrimSpace(in.AccountType) != "" {
		reqType, err := validAccountType(in.AccountType)
		if err != nil {
			return nil, err
		}
		if reqType != wantType {
			if wantType == "team" {
				return nil, bad("当前为团队赛，仅可生成团队账号")
			}
			return nil, bad("当前为个人赛，仅可生成个人账号")
		}
	}
	if accountType == "team" && in.ResetRequired {
		return nil, bad("团队账号不能要求自行改密")
	}
	in.NamePrefix = strings.TrimSpace(in.NamePrefix)
	in.BatchTag = strings.TrimSpace(in.BatchTag)
	if len(in.BatchTag) > 64 {
		return nil, bad("批次标识过长（最多 64 字符）")
	}
	if in.BatchTag == "" {
		in.BatchTag = fmt.Sprintf("contest-%d-%s", in.ContestID, time.Now().Format("20060102-150405"))
	}
	if in.Digits == 0 {
		in.Digits = 3
	}
	if in.Digits < 1 || in.Digits > 6 {
		return nil, bad("编号位数须在 1 到 6 之间")
	}
	if in.StartNumber < 0 {
		return nil, bad("起始编号不能为负数")
	}
	customNames := make([]string, 0, len(in.CustomNames))
	for _, raw := range in.CustomNames {
		trimmed := strings.TrimSpace(raw)
		if trimmed != "" {
			if len(trimmed) > 80 {
				return nil, bad("显示名称过长：" + trimmed)
			}
			customNames = append(customNames, trimmed)
		}
	}
	if len(customNames) == 0 && in.NamePrefix == "" {
		return nil, bad("请填写显示名称前缀或粘贴自定义名称列表")
	}
	count := in.Count
	if len(customNames) > 0 {
		count = len(customNames)
	}
	if count < 1 || count > 500 {
		return nil, bad("单次生成数量须在 1 到 500 之间")
	}
	mode := strings.ToLower(strings.TrimSpace(in.PasswordMode))
	if mode == "" {
		mode = "random"
	}
	if mode != "random" && mode != "fixed" {
		return nil, bad("密码策略无效，仅支持 random 或 fixed")
	}
	if mode == "fixed" && (len(in.FixedPassword) < 8 || len(in.FixedPassword) > 128) {
		return nil, bad("统一初始密码长度须为 8 到 128 字节")
	}
	var ips []string
	if in.IPRestricted {
		ips, err = validateIPRules(in.IPs, 200)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, bad("启用 IP 限制时白名单不能为空")
		}
	}

	type pendingAccount struct {
		name     string
		password string
		hash     string
	}
	items := make([]pendingAccount, count)
	passwords := make([]string, count)
	names := make([]string, count)
	seenNames := make(map[string]bool, count)
	for i := 0; i < count; i++ {
		num := in.StartNumber + i
		name := fmt.Sprintf("%s%0*d", in.NamePrefix, in.Digits, num)
		if len(customNames) > 0 {
			name = customNames[i]
		}
		if len(name) > 80 {
			return nil, bad("显示名称过长")
		}
		lowerName := strings.ToLower(name)
		if seenNames[lowerName] {
			return nil, bad("生成列表中存在重复的显示名称：" + name)
		}
		seenNames[lowerName] = true
		pw := in.FixedPassword
		if mode == "random" {
			pw, err = randomReadablePassword(10)
			if err != nil {
				return nil, err
			}
		}
		items[i] = pendingAccount{name: name, password: pw}
		names[i] = name
		passwords[i] = pw
	}

	conflicts, err := list(q.db, func(s scanner) (string, error) {
		var n string
		err := s.Scan(&n)
		return n, err
	}, "SELECT name FROM users WHERE contest_id=? AND lower(name) IN (SELECT lower(value) FROM json_each(?)) LIMIT 5", in.ContestID, encode(names))
	if err != nil {
		return nil, err
	}
	if len(conflicts) > 0 {
		return nil, problemError{status: 409, msg: "本场比赛中以下显示名称已存在，请更换名称前缀或起始编号：" + strings.Join(conflicts, "、")}
	}

	hashes, err := hashPasswordsConcurrently(q.Context(), passwords)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].hash = hashes[i]
	}

	encodedIPs := encode(ips)
	if ips == nil {
		encodedIPs = "[]"
	}
	created := make([]generatedAccount, 0, count)
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := q.recheckCreation(tx, in.ContestID, accountType); err != nil {
			return err
		}
		usedUsernames := map[string]bool{}
		for _, item := range items {
			username, err := generateUniqueContestUsername(tx, in.ContestID, accountType, usedUsernames)
			if err != nil {
				return err
			}
			res, err := tx.Exec(
				"INSERT INTO users(username,password,name,role,state,account_type,contest_batch,contest_id) VALUES(?,?,?,'STUDENT','active',?,?,?)",
				username, item.hash, item.name, accountType, in.BatchTag, in.ContestID,
			)
			if err != nil {
				return err
			}
			uid, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(
				"INSERT INTO account_details(uid,profile,ips,restricted,reset_required) VALUES(?,'{}',?,?,?)",
				uid, encodedIPs, in.IPRestricted, in.ResetRequired,
			); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT OR IGNORE INTO allowed_users(activity,uid) VALUES(?,?)", in.ContestID, uid); err != nil {
				return err
			}
			created = append(created, generatedAccount{
				UID:          uid,
				Username:     username,
				Name:         item.name,
				Password:     item.password,
				AccountType:  accountType,
				Type:         accountTypeLabel(accountType),
				ContestID:    in.ContestID,
				State:        "active",
				ContestBatch: in.BatchTag,
				TeamMembers:  []teamMemberBrief{},
			})
		}
		if err := q.Context().Err(); err != nil {
			return err
		}
		return audit(tx, q.user, "users.batchGenerate", object{
			"count":       count,
			"accountType": accountType,
			"batchTag":    in.BatchTag,
			"contestId":   in.ContestID,
			"ipLimited":   in.IPRestricted,
		})
	})
	if err != nil {
		return nil, err
	}
	return object{"batchTag": in.BatchTag, "accounts": created}, nil
}

type pendingContestAccountInput struct {
	Name          string   `json:"name"`
	Password      string   `json:"password"`
	Members       []string `json:"members"`
	IPs           []string `json:"ips"`
	ResetRequired bool     `json:"resetRequired"`
	BatchTag      string   `json:"batchTag"`
}

type preparedContestAccount struct {
	rowNum        int
	name          string
	password      string
	hash          string
	members       []string
	resolvedMems  []teamMemberBrief
	ips           []string
	resetRequired bool
	batchTag      string
}

func parseContestAccountsExcelRows(q *request, accountType string) ([]pendingContestAccountInput, error) {
	headers := []string{"name", "password", "ips"}
	if accountType == "team" {
		headers = []string{"name", "password", "members", "ips"}
	}
	file, err := excelize.OpenReader(q.Body, excelize.Options{UnzipSizeLimit: 32 << 20, UnzipXMLSizeLimit: 8 << 20})
	if err != nil {
		return nil, bad("请上传有效的 .xlsx 文件")
	}
	defer file.Close()
	sheetName := file.GetSheetName(0)
	if sheetName == "" {
		return nil, bad("首张工作表不存在")
	}
	rowsIter, err := file.Rows(sheetName)
	if err != nil {
		return nil, bad("首张工作表不存在")
	}
	defer rowsIter.Close()

	var rawRows [][]string
	for rowsIter.Next() {
		if len(rawRows) > 500 {
			return nil, bad("单次最多导入 500 个账号")
		}
		if err := q.Context().Err(); err != nil {
			return nil, err
		}
		cells, err := rowsIter.Columns()
		if err != nil || len(cells) > len(headers) {
			return nil, bad("表格内容或列数不符合模板")
		}
		row := make([]string, len(headers))
		for i := range headers {
			cell, _ := excelize.CoordinatesToCellName(i+1, len(rawRows)+1)
			if formula, e := file.GetCellFormula(sheetName, cell); e != nil || formula != "" {
				return nil, bad("账号模板仅支持文本值，请移除公式")
			}
			if i >= len(cells) {
				continue
			}
			x := cells[i]
			row[i] = strings.TrimSpace(x)
			if i == 1 && len(rawRows) > 0 {
				row[i] = x
			}
		}
		if len(rawRows) == 0 {
			for i, expected := range headers {
				if !strings.EqualFold(row[i], expected) {
					return nil, bad("表头不符合模板，请先下载对应账号类型的 Excel 模板")
				}
			}
		}
		rawRows = append(rawRows, row)
	}
	if rowsIter.Error() != nil || len(rawRows) < 2 {
		return nil, bad("工作表损坏或无有效数据行")
	}

	out := make([]pendingContestAccountInput, 0, len(rawRows)-1)
	for _, row := range rawRows[1:] {
		blank := true
		for _, c := range row {
			if c != "" {
				blank = false
				break
			}
		}
		if blank {
			continue
		}
		item := pendingContestAccountInput{
			Name:     row[0],
			Password: row[1],
		}
		if accountType == "team" {
			item.Members = splitListCell(row[2])
			item.IPs = splitListCell(row[3])
		} else {
			item.IPs = splitListCell(row[2])
		}
		out = append(out, item)
	}
	if len(out) == 0 {
		return nil, bad("表格中没有可导入的数据行")
	}
	return out, nil
}

func validateAndPreparePendingAccounts(q *request, contestID int64, accountType string, raw []pendingContestAccountInput, hashPasswords bool) ([]preparedContestAccount, error) {
	if len(raw) == 0 || len(raw) > 500 {
		return nil, bad("单次最多处理 1 至 500 个待创建账号")
	}
	prepared := make([]preparedContestAccount, 0, len(raw))
	seenNames := map[string]bool{}
	names := make([]string, 0, len(raw))
	passwords := make([]string, 0, len(raw))

	for idx, item := range raw {
		if err := q.Context().Err(); err != nil {
			return nil, err
		}
		if accountType == "team" && item.ResetRequired {
			return nil, bad("团队账号不能要求自行改密")
		}
		rowNum := idx + 1
		name := strings.TrimSpace(item.Name)
		pw := item.Password
		if name == "" {
			return nil, bad(fmt.Sprintf("第 %d 条显示名称不能为空", rowNum))
		}
		if len(name) > 80 {
			return nil, bad(fmt.Sprintf("第 %d 条显示名称过长", rowNum))
		}
		lowerName := strings.ToLower(name)
		if seenNames[lowerName] {
			return nil, bad(fmt.Sprintf("第 %d 条显示名称在列表中重复：%s", rowNum, name))
		}
		seenNames[lowerName] = true
		if pw == "" {
			if hashPasswords {
				var err error
				pw, err = randomReadablePassword(10)
				if err != nil {
					return nil, err
				}
			}
		} else if len(pw) < 8 || len(pw) > 128 {
			return nil, bad(fmt.Sprintf("第 %d 条密码长度须为 8 到 128 字节", rowNum))
		}
		var ips []string
		if len(item.IPs) > 0 {
			var err error
			ips, err = validateIPRules(item.IPs, 200)
			if err != nil {
				return nil, bad(fmt.Sprintf("第 %d 条 IP 规则无效：%s", rowNum, err.Error()))
			}
		}
		var cleanMembers []string
		resolvedMems := []teamMemberBrief{}
		if accountType == "team" && len(item.Members) > 0 {
			seenMem := map[int64]bool{}
			for _, mRaw := range item.Members {
				key := strings.TrimSpace(mRaw)
				if key == "" {
					continue
				}
				if err := unambiguousStudent(q.db, key); err != nil {
					return nil, err
				}
				var m teamMemberBrief
				var mType string
				var mCID int64
				err := q.db.QueryRow(
					"SELECT id, username, name, account_type, contest_id FROM users WHERE role='STUDENT' AND state='active' AND (lower(username)=lower(?) OR id=?) ORDER BY lower(username)=lower(?) DESC LIMIT 1",
					key, number(key), key,
				).Scan(&m.ID, &m.Username, &m.Name, &mType, &mCID)
				if errors.Is(err, sql.ErrNoRows) {
					return nil, bad(fmt.Sprintf("第 %d 条绑定成员不存在或已停用：%s", rowNum, key))
				}
				if err != nil {
					return nil, err
				}
				if mType != "personal" || mCID > 0 {
					return nil, bad(fmt.Sprintf("第 %d 条只能绑定站内普通个人账号：%s", rowNum, key))
				}
				if seenMem[m.ID] {
					continue
				}
				seenMem[m.ID] = true
				if len(resolvedMems) >= 10 {
					return nil, bad(fmt.Sprintf("第 %d 条队伍绑定成员不能超过 10 人", rowNum))
				}
				resolvedMems = append(resolvedMems, m)
				cleanMembers = append(cleanMembers, m.Username)
			}
		}
		batchTag := strings.TrimSpace(item.BatchTag)
		if len(batchTag) > 64 {
			return nil, bad("批次标识过长（最多 64 字符）")
		}
		prepared = append(prepared, preparedContestAccount{
			rowNum:        rowNum,
			name:          name,
			password:      pw,
			members:       cleanMembers,
			resolvedMems:  resolvedMems,
			ips:           ips,
			resetRequired: item.ResetRequired,
			batchTag:      batchTag,
		})
		names = append(names, name)
		passwords = append(passwords, pw)
	}

	if contestID > 0 {
		conflicts, err := list(q.db, func(s scanner) (string, error) {
			var n string
			err := s.Scan(&n)
			return n, err
		}, "SELECT name FROM users WHERE contest_id=? AND lower(name) IN (SELECT lower(value) FROM json_each(?)) LIMIT 5", contestID, encode(names))
		if err != nil {
			return nil, err
		}
		if len(conflicts) > 0 {
			return nil, problemError{status: 409, msg: "本场比赛中以下显示名称已存在，请修改后重试：" + strings.Join(conflicts, "、")}
		}
	}

	if hashPasswords {
		hashes, err := hashPasswordsConcurrently(q.Context(), passwords)
		if err != nil {
			return nil, err
		}
		for i := range prepared {
			prepared[i].hash = hashes[i]
		}
	}
	return prepared, nil
}

func insertPreparedContestAccounts(tx *sql.Tx, actor User, contestID int64, accountType, defaultBatchTag string, prepared []preparedContestAccount) ([]generatedAccount, error) {
	created := make([]generatedAccount, 0, len(prepared))
	usedUsernames := map[string]bool{}
	for _, item := range prepared {
		batchTag := item.batchTag
		if batchTag == "" {
			batchTag = defaultBatchTag
		}
		username, err := generateUniqueContestUsername(tx, contestID, accountType, usedUsernames)
		if err != nil {
			return nil, err
		}
		res, err := tx.Exec(
			"INSERT INTO users(username,password,name,role,state,account_type,contest_batch,contest_id) VALUES(?,?,?,'STUDENT','active',?,?,?)",
			username, item.hash, item.name, accountType, batchTag, contestID,
		)
		if err != nil {
			return nil, err
		}
		uid, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		encodedIPs := encode(item.ips)
		if item.ips == nil {
			encodedIPs = "[]"
		}
		if _, err := tx.Exec(
			"INSERT INTO account_details(uid,profile,ips,restricted,reset_required) VALUES(?,'{}',?,?,?)",
			uid, encodedIPs, len(item.ips) > 0, item.resetRequired,
		); err != nil {
			return nil, err
		}
		memberBriefs := []teamMemberBrief{}
		if accountType == "team" && len(item.members) > 0 {
			if err := replaceTeamAccountMembers(tx, uid, item.members); err != nil {
				return nil, bad(fmt.Sprintf("第 %d 条：%s", item.rowNum, err.Error()))
			}
			mMap, err := loadTeamMembers(tx, []int64{uid})
			if err != nil {
				return nil, err
			}
			if m := mMap[uid]; len(m) > 0 {
				memberBriefs = m
			}
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO allowed_users(activity,uid) VALUES(?,?)", contestID, uid); err != nil {
			return nil, err
		}
		created = append(created, generatedAccount{
			UID:          uid,
			Username:     username,
			Name:         item.name,
			Password:     item.password,
			AccountType:  accountType,
			Type:         accountTypeLabel(accountType),
			ContestID:    contestID,
			State:        "active",
			ContestBatch: batchTag,
			TeamMembers:  memberBriefs,
		})
	}
	if err := audit(tx, actor, "contestAccount.batchCreate", object{
		"contestId":   contestID,
		"accountType": accountType,
		"count":       len(created),
		"batchTag":    defaultBatchTag,
	}); err != nil {
		return nil, err
	}
	return created, nil
}

func previewAccountsResponse(accountType string, prepared []preparedContestAccount) object {
	out := make([]object, 0, len(prepared))
	for _, item := range prepared {
		members := item.members
		if members == nil {
			members = []string{}
		}
		ips := item.ips
		if ips == nil {
			ips = []string{}
		}
		out = append(out, object{
			"name":          item.name,
			"password":      item.password,
			"accountType":   accountType,
			"type":          accountTypeLabel(accountType),
			"members":       members,
			"teamMembers":   item.resolvedMems,
			"ips":           ips,
			"resetRequired": item.resetRequired,
			"batchTag":      item.batchTag,
		})
	}
	return object{"accounts": out}
}

func previewValidateContestAccounts(q *request) (any, error) {
	var in struct {
		ContestID   int64                        `json:"contestId"`
		AccountType string                       `json:"accountType"`
		Accounts    []pendingContestAccountInput `json:"accounts"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	accountType, err := validAccountType(in.AccountType)
	if err != nil {
		return nil, err
	}
	prepared, err := validateAndPreparePendingAccounts(q, in.ContestID, accountType, in.Accounts, false)
	if err != nil {
		return nil, err
	}
	return previewAccountsResponse(accountType, prepared), nil
}

func parseContestAccountsExcelPreview(q *request) (any, error) {
	contestID := number(q.param("contestId"))
	accountType, err := validAccountType(q.param("accountType"))
	if err != nil {
		return nil, err
	}
	raw, err := parseContestAccountsExcelRows(q, accountType)
	if err != nil {
		return nil, err
	}
	prepared, err := validateAndPreparePendingAccounts(q, contestID, accountType, raw, false)
	if err != nil {
		return nil, err
	}
	return previewAccountsResponse(accountType, prepared), nil
}

func importContestAccountsExcel(q *request) (any, error) {
	contestID := q.id()
	if err := q.limit("contest-create", 10); err != nil {
		return nil, err
	}
	accountType, err := q.contestAccountType(q.db, contestID)
	if err != nil {
		return nil, err
	}
	raw, err := parseContestAccountsExcelRows(q, accountType)
	if err != nil {
		return nil, err
	}
	prepared, err := validateAndPreparePendingAccounts(q, contestID, accountType, raw, true)
	if err != nil {
		return nil, err
	}
	batchTag := fmt.Sprintf("contest-%d-xlsx-%s", contestID, time.Now().Format("20060102-150405"))
	var created []generatedAccount
	err = transaction(q.db, func(tx *sql.Tx) error {
		if err := q.recheckCreation(tx, contestID, accountType); err != nil {
			return err
		}
		var err error
		created, err = insertPreparedContestAccounts(tx, q.user, contestID, accountType, batchTag, prepared)
		if err != nil {
			return err
		}
		return q.Context().Err()
	})
	if err != nil {
		return nil, err
	}
	return object{"batchTag": batchTag, "accounts": created}, nil
}

func exportGeneratedCredentials(q *request) (any, error) {
	var in struct {
		Title    string `json:"title"`
		Accounts []struct {
			UID          int64             `json:"uid"`
			Username     string            `json:"username"`
			Name         string            `json:"name"`
			Password     string            `json:"password"`
			AccountType  string            `json:"accountType"`
			Type         string            `json:"type"`
			ContestID    int64             `json:"contestId"`
			State        string            `json:"state"`
			ContestBatch string            `json:"contestBatch"`
			TeamMembers  []teamMemberBrief `json:"teamMembers"`
		} `json:"accounts"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if len(in.Accounts) == 0 || len(in.Accounts) > 1000 {
		return nil, bad("请提供 1 至 1000 条待导出的账号凭据")
	}
	workbook := excelize.NewFile()
	defer workbook.Close()
	sheet := "账号分发单"
	_ = workbook.SetSheetName("Sheet1", sheet)
	hasTeam := false
	for _, acc := range in.Accounts {
		if acc.AccountType == "team" {
			hasTeam = true
			break
		}
	}
	header := []string{"登录账号", "显示名称", "账号类型", "初始密码"}
	if hasTeam {
		header = append(header, "绑定成员")
	}
	if err := workbook.SetSheetRow(sheet, "A1", &header); err != nil {
		return nil, err
	}
	for i, acc := range in.Accounts {
		typeText := "个人比赛"
		if acc.AccountType == "team" {
			typeText = "团队比赛"
		}
		row := []string{acc.Username, acc.Name, typeText, acc.Password}
		if hasTeam {
			names := make([]string, 0, len(acc.TeamMembers))
			for _, m := range acc.TeamMembers {
				names = append(names, fmt.Sprintf("%s(%s)", m.Name, m.Username))
			}
			row = append(row, strings.Join(names, "、"))
		}
		for col, value := range row {
			cell, err := excelize.CoordinatesToCellName(col+1, i+2)
			if err != nil {
				return nil, err
			}
			if err := workbook.SetCellStr(sheet, cell, value); err != nil {
				return nil, err
			}
		}
	}
	_ = workbook.SetColWidth(sheet, "A", "A", 20)
	_ = workbook.SetColWidth(sheet, "B", "B", 24)
	_ = workbook.SetColWidth(sheet, "C", "C", 14)
	_ = workbook.SetColWidth(sheet, "D", "D", 20)
	if hasTeam {
		_ = workbook.SetColWidth(sheet, "E", "E", 32)
	}
	buf, err := workbook.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	filename := "contest-accounts.xlsx"
	if strings.TrimSpace(in.Title) != "" {
		safe := strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
				return r
			}
			return '-'
		}, strings.TrimSpace(in.Title))
		safe = strings.Trim(safe, "-")
		if safe != "" {
			if len(safe) > 40 {
				safe = safe[:40]
			}
			filename = safe + "-accounts.xlsx"
		}
	}
	return attachment{spreadsheetMime, filename, buf.Bytes()}, nil
}

func resolveAccountsFromTokens(q *request, tokens []string, wantType string, contestID int64) (object, error) {
	if contestID > 0 {
		if err := q.requireContestManager(q.db, contestID); err != nil {
			return nil, err
		}
	}
	found := []object{}
	missingNames := []string{}
	skippedNames := []string{}
	seenUID := map[int64]bool{}
	seenRaw := map[string]bool{}
	for _, raw := range tokens {
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		lowerKey := strings.ToLower(key)
		if seenRaw[lowerKey] {
			continue
		}
		seenRaw[lowerKey] = true
		if err := unambiguousStudent(q.db, key); err != nil {
			return nil, err
		}
		var uid, acctCID int64
		var username, name, accountType, state, batch string
		err := q.db.QueryRow(
			"SELECT id,username,name,account_type,contest_id,state,contest_batch FROM users WHERE role='STUDENT' AND state='active' AND (lower(username)=lower(?) OR id=?) ORDER BY lower(username)=lower(?) DESC LIMIT 1",
			key, number(key), key,
		).Scan(&uid, &username, &name, &accountType, &acctCID, &state, &batch)
		if errors.Is(err, sql.ErrNoRows) {
			missingNames = append(missingNames, key)
			continue
		}
		if err != nil {
			return nil, err
		}
		if wantType != "" && accountType != wantType {
			skippedNames = append(skippedNames, key)
			continue
		}
		if acctCID > 0 && acctCID != contestID {
			skippedNames = append(skippedNames, key)
			continue
		}
		if seenUID[uid] {
			continue
		}
		seenUID[uid] = true
		if !slices.Contains([]string{"personal", "team"}, accountType) {
			accountType = "personal"
		}
		found = append(found, object{
			"uid":          uid,
			"username":     username,
			"name":         name,
			"accountType":  accountType,
			"type":         accountTypeLabel(accountType),
			"contestId":    acctCID,
			"state":        state,
			"contestBatch": batch,
			"teamMembers":  []teamMemberBrief{},
		})
	}
	return object{"found": found, "missing": missingNames, "skipped": skippedNames}, nil
}

func resolveContestAccounts(q *request) (any, error) {
	var in struct {
		Usernames   []string `json:"usernames"`
		AccountType string   `json:"accountType"`
		ContestID   int64    `json:"contestId"`
	}
	if err := q.read(&in); err != nil {
		return nil, err
	}
	if len(in.Usernames) == 0 || len(in.Usernames) > 1000 {
		return nil, bad("请提供 1 至 1000 个用户名或 UID")
	}
	wantType := strings.ToLower(strings.TrimSpace(in.AccountType))
	if wantType != "" && wantType != "personal" && wantType != "team" {
		return nil, bad("账号类型无效")
	}
	return resolveAccountsFromTokens(q, in.Usernames, wantType, in.ContestID)
}

func resolveContestAccountsExcel(q *request) (any, error) {
	contestID := number(q.param("contestId"))
	file, err := excelize.OpenReader(q.Body, excelize.Options{UnzipSizeLimit: 32 << 20, UnzipXMLSizeLimit: 8 << 20})
	if err != nil {
		return nil, bad("请上传有效的 .xlsx 文件")
	}
	defer file.Close()
	sheetName := file.GetSheetName(0)
	if sheetName == "" {
		return nil, bad("首张工作表不存在")
	}
	rowsIter, err := file.Rows(sheetName)
	if err != nil {
		return nil, bad("首张工作表不存在")
	}
	defer rowsIter.Close()

	tokens := []string{}
	line := 0
	for rowsIter.Next() {
		line++
		if line > 1001 {
			return nil, bad("单次最多导入 1000 个账号")
		}
		cells, err := rowsIter.Columns()
		if err != nil {
			return nil, bad("表格读取失败")
		}
		if len(cells) > 1 {
			return nil, bad("白名单仅支持一列账号")
		}
		if formula, e := file.GetCellFormula(sheetName, "A"+strconv.Itoa(line)); e != nil || formula != "" {
			return nil, bad("白名单不支持公式")
		}
		val := ""
		if len(cells) > 0 {
			val = strings.TrimSpace(cells[0])
		}
		if line == 1 {
			switch strings.ToLower(val) {
			case "username", "账号", "用户名", "登录账号", "uid":
				continue
			}
			return nil, bad("请使用含 username 表头的白名单模板")
		}
		if val == "" {
			continue
		}
		tokens = append(tokens, val)
	}
	if rowsIter.Error() != nil || len(tokens) == 0 {
		return nil, bad("表格中没有有效的账号数据")
	}
	return resolveAccountsFromTokens(q, tokens, "personal", contestID)
}
