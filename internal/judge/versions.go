package judge

import (
	"context"
	"debug/elf"
	"debug/pe"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	defaultVersion  = "1.14.2"
	minBinaryBytes  = 1 << 20
	maxBinaryBytes  = 64 << 20
	defaultDLPrefix = "https://github.com/criyle/go-judge/releases/download"
)

type Release struct {
	Version   string
	Checksums map[string]string
}

// 官方发行版清单（按最新优先排序），摘要取自 GitHub Releases 官方资产。
var officialReleases = []Release{
	{
		Version: "1.14.2",
		Checksums: map[string]string{
			"linux_amd64":   "0f38f7a09a4c583585852f54ebdf08b6b852fdc659fed104363d1151ce1f95a8",
			"linux_arm64":   "c24ada7327ffd50a1bb60f3c846acfe557f2772593ce9f078900dc5b55a2fbdc",
			"windows_amd64": "ac062d0d152356a86892ff40148e9686ff199d4bce0253f5f4c6e71c8f8f5eb9",
			"windows_arm64": "edbea2a9e999bee64194071e6dad53c321ebed7c19ee2ea96df05495573a8fec",
		},
	},
	{
		Version: "1.14.1",
		Checksums: map[string]string{
			"linux_amd64":   "9fae8eb5d47503cdd26bd01df5fe1857d9c001e68f6e2e48e0c7b0f93720327e",
			"linux_arm64":   "b8dfa8d70cc301f78eaf7be4813e1806c2c502f9f095cb682ba619c0d4868d9a",
			"windows_amd64": "021bd390de60212c6875496bb4f1797a5d22693ef2459651856f1937d3309d3a",
			"windows_arm64": "0dd1b142463dd762f658dccfaa6ddecb1d8b869be8120d88aad8fb43cdf1c2d1",
		},
	},
	{
		Version: "1.14.0",
		Checksums: map[string]string{
			"linux_amd64":   "b49c711f22dfce6c2d3620ff71eb9bc284de5d474ffe73b286b7ede64d72c634",
			"linux_arm64":   "6d2e8ba9573efd3b75366b3c5a1139f35a799f09a7c0a615fb228df072661dba",
			"windows_amd64": "3418c7eca63e26b2ce1de82e79f888311040eaeb26a72ade4fa8a8b9d30b5bd2",
			"windows_arm64": "918482c06aea3f49aa30d71c4c8f8dd0eb75911c19962f9039991f06cebedf9c",
		},
	},
	{
		Version: "1.13.3",
		Checksums: map[string]string{
			"linux_amd64":   "509782f8959987256d99ac6dc8062ec593d776f291401c8e0c28bdc48dcd1880",
			"linux_arm64":   "dbc21dfdb9e72a6584b697ea1bb2f29e47349aa3ad8d1d75e70911539b0e03d7",
			"windows_amd64": "07b65716be566fbc4abb455c080db6e9c7d1c15fbc9c18fd1f5b3ea264722fac",
			"windows_arm64": "b97161458b1221e0cec8c513332cfe142c19ca9481df1300da81153c0c8ab1be",
		},
	},
}

var validVersionRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,39}$`)

func sanitizeVersion(raw string) (string, error) {
	v := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if !validVersionRe.MatchString(v) || strings.Contains(v, "..") {
		return "", errors.New("版本号格式无效，仅支持字母、数字、点、短横线与下划线")
	}
	return v, nil
}

func findOfficialRelease(ver string) (Release, bool) {
	v := strings.TrimPrefix(strings.TrimSpace(ver), "v")
	for _, rel := range officialReleases {
		if rel.Version == v {
			return rel, true
		}
	}
	return Release{}, false
}

func binaryFilename(ver, platform string) string {
	suffix := ""
	if strings.HasPrefix(platform, "windows_") {
		suffix = ".exe"
	}
	return "go-judge_" + ver + "_" + platform + suffix
}

func releaseDownloadURL(ver, filename string) string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("OJ_JUDGE_DOWNLOAD_BASE")), "/")
	if base == "" {
		base = defaultDLPrefix
	}
	return base + "/v" + ver + "/" + filename
}

type InstalledVersion struct {
	Version     string `json:"version"`
	Filename    string `json:"filename"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	Source      string `json:"source"` // remote | upload | legacy
	Verified    bool   `json:"verified"`
	InstalledAt int64  `json:"installedAt"`
	Active      bool   `json:"active"`
}

type judgeMeta struct {
	ActiveVersion string                       `json:"activeVersion"`
	Versions      map[string]InstalledVersion  `json:"versions"`
}

func loadJudgeMeta(path string) judgeMeta {
	meta := judgeMeta{
		ActiveVersion: defaultVersion,
		Versions:      make(map[string]InstalledVersion),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return meta
	}
	_ = json.Unmarshal(data, &meta)
	if meta.Versions == nil {
		meta.Versions = make(map[string]InstalledVersion)
	}
	if meta.ActiveVersion == "" {
		meta.ActiveVersion = defaultVersion
	}
	return meta
}

func saveJudgeMeta(path string, meta judgeMeta) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".judge-meta-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func validateExecutable(path, goos, goarch string) error {
	switch goos {
	case "linux":
		f, err := elf.Open(path)
		if err != nil {
			return errors.New("上传文件不是有效的 Linux ELF 可执行程序")
		}
		defer f.Close()
		if f.Class != elf.ELFCLASS64 || (f.Type != elf.ET_EXEC && f.Type != elf.ET_DYN) {
			return errors.New("上传文件不是受支持的 64 位 Linux 可执行文件")
		}
		switch goarch {
		case "amd64":
			if f.Machine != elf.EM_X86_64 {
				return errors.New("二进制架构不匹配：服务器需要 linux_amd64")
			}
		case "arm64":
			if f.Machine != elf.EM_AARCH64 {
				return errors.New("二进制架构不匹配：服务器需要 linux_arm64")
			}
		default:
			return fmt.Errorf("暂不支持校验架构 %s_%s", goos, goarch)
		}
		return nil
	case "windows":
		f, err := pe.Open(path)
		if err != nil {
			return errors.New("上传文件不是有效的 Windows PE 可执行程序")
		}
		defer f.Close()
		switch goarch {
		case "amd64":
			if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
				return errors.New("二进制架构不匹配：服务器需要 windows_amd64")
			}
		case "arm64":
			if f.Machine != pe.IMAGE_FILE_MACHINE_ARM64 {
				return errors.New("二进制架构不匹配：服务器需要 windows_arm64")
			}
		default:
			return fmt.Errorf("暂不支持校验架构 %s_%s", goos, goarch)
		}
		return nil
	default:
		return fmt.Errorf("当前平台 %s/%s 暂不支持自定义上传校验", goos, goarch)
	}
}

func probeBinaryVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "-version")
	cmd.Env = []string{}
	if runtime.GOOS == "windows" {
		if sr := os.Getenv("SystemRoot"); sr != "" {
			cmd.Env = append(cmd.Env, "SystemRoot="+sr)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("执行判题机版本探测失败：%v", err)
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "", errors.New("判题机版本探测返回空输出")
	}
	if len(text) > 200 {
		text = text[:200]
	}
	return text, nil
}
