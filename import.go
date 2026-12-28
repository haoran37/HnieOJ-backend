package main

import (
	"errors"
	"github.com/xuri/excelize/v2"
	"strings"
)

var importHeaders = map[string][]string{
	"users":         {"uid", "username", "email", "password", "phone", "avatar", "collegeId", "classId", "grade", "accountType"},
	"registrations": {"uid", "username", "password", "email", "collegeId", "classId", "grade", "qq"},
}

const spreadsheetMime = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

func templateWorkbook(q *request) (any, error) {
	kind := q.PathValue("kind")
	headers, ok := importHeaders[kind]
	if !ok {
		return nil, missing
	}
	f := excelize.NewFile()
	defer f.Close()
	if err := f.SetSheetRow("Sheet1", "A1", &headers); err != nil {
		return nil, err
	}
	buf, err := f.WriteToBuffer()
	if err != nil {
		return nil, err
	}
	return attachment{spreadsheetMime, kind + ".xlsx", buf.Bytes()}, nil
}

func sheetRows(q *request, headers []string) ([][]string, error) {
	file, err := excelize.OpenReader(q.Body, excelize.Options{UnzipSizeLimit: 32 << 20, UnzipXMLSizeLimit: 8 << 20})
	if err != nil {
		return nil, bad("请上传有效的 .xlsx 文件")
	}
	defer file.Close()
	sheet, err := file.Rows(file.GetSheetName(0))
	if err != nil {
		return nil, bad("首张工作表不存在")
	}
	defer sheet.Close()
	rows := [][]string{}
	for sheet.Next() {
		if len(rows) > 1000 {
			return nil, bad("一次最多导入 1000 行")
		}
		cells, err := sheet.Columns()
		if err != nil || len(cells) > len(headers) {
			return nil, bad("表格内容或列数不符合模板")
		}
		row := make([]string, len(headers))
		for i, x := range cells {
			row[i] = strings.TrimSpace(x)
		}
		if len(rows) == 0 {
			for i, key := range headers {
				if key == "accountType" && row[i] == "" {
					continue
				}
				if row[i] != key {
					return nil, bad("表头不符合模板，请下载相应模板")
				}
			}
		}
		rows = append(rows, row)
	}
	if sheet.Error() != nil || len(rows) < 2 {
		return nil, bad("工作表损坏或无数据")
	}
	return rows[1:], nil
}

// 每行独立提交，部分失败时能定位到原 Excel 行号。
func importWorkbook(q *request) (any, error) {
	kind := q.PathValue("kind")
	headers, ok := importHeaders[kind]
	if !ok {
		return nil, missing
	}
	registration := kind == "registrations"
	rows, err := sheetRows(q, headers)
	if err != nil {
		return nil, err
	}
	result := []object{}
	success := 0
	for i, row := range rows {
		if err = q.Context().Err(); err != nil {
			return nil, err
		}
		values := map[string]string{}
		blank := true
		for j, k := range headers {
			values[k] = row[j]
			blank = blank && row[j] == ""
		}
		if blank {
			continue
		}
		item := object{"row": i + 2, "uid": values["uid"]}
		result = append(result, item)
		in := accountInput{User: User{Username: values["uid"], Name: values["username"], Email: values["email"], AccountType: values["accountType"],
			Extra: &personal{Phone: values["phone"], Avatar: values["avatar"], CollegeID: values["collegeId"], ClassID: values["classId"], Grade: values["grade"], QQ: values["qq"]}}, Password: values["password"]}
		if in.Username == "" || in.Name == "" || registration && (in.Email == "" || in.Password == "" || in.Extra.CollegeID == "" || in.Extra.ClassID == "" || in.Extra.Grade == "" || in.Extra.QQ == "") {
			item["error"] = "必填字段缺失"
			continue
		}
		out, err := createAccount(q, in, false, registration)
		if err != nil {
			var e problemError
			switch {
			case errors.As(err, &e):
				item["error"] = e.msg
			case strings.Contains(err.Error(), "UNIQUE constraint"):
				item["error"] = "账号或邮箱重复"
			default:
				return nil, err
			}
			continue
		}
		success++
		if pw, ok := out["initialPassword"]; ok {
			item["initialPassword"] = pw
		}
	}
	return object{"success": success, "failed": len(result) - success, "rows": result}, nil
}
