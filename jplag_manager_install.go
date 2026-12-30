package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type jpPackage struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	SHA       string `json:"sha256"`
	License   string `json:"license"`
	Max       int64  `json:"maxBytes"`
	Installed bool   `json:"installed"`
	Source    string `json:"source"`
	size      int64
}
type jpVersion struct {
	Version    string          `json:"version"`
	Jar        jpPackage       `json:"jar"`
	JDK        jpPackage       `json:"jdk"`
	Verified   bool            `json:"verified"`
	Languages  map[string]bool `json:"languages"`
	Referenced bool            `json:"referenced"`
	Installed  bool            `json:"installed"`
	Problem    string          `json:"problem"`
}

// 只接受固定官方产物，版本 ID 同时锁定 JDK、平台和架构。
func jpCatalog(platform string) []jpVersion {
	type release struct {
		tag, file, win, linux string
		winSize, linuxSize    int64
	}
	out := []jpVersion{}
	for _, r := range []release{
		{"25.0.5.1%2B2", "25.0.5.1_2", "849d380ab0a64d9098e7d3a2de28beb73841c3b255c8284f019ccd8748c5eb5b", "760f91b22c3efc9bd1b64ff950598231be82928cc807e30691a0e7a2995a62c0", 141295462, 141362230},
		{"25.0.2%2B10", "25.0.2_10", "06ac5f5444a1269dd11d11cbb7ab6ebaecedc60dc1caca82cdb56f29100b7b8c", "987387933b64b9833846dee373b640440d3e1fd48a04804ec01a6dbf718e8ab8", 141062656, 140949044},
	} {
		var hash, filename string
		var size int64
		switch platform {
		case "windows_amd64":
			hash, size, filename = r.win, r.winSize, "OpenJDK25U-jdk_x64_windows_hotspot_"+r.file+".zip"
		case "linux_amd64":
			hash, size, filename = r.linux, r.linuxSize, "OpenJDK25U-jdk_x64_linux_hotspot_"+r.file+".tar.gz"
		default:
			return out
		}
		out = append(out, jpVersion{
			Version: "6.3.0-jdk" + r.file + "-" + platform,
			Jar:     jpPackage{Name: "JPlag 6.3.0", URL: "https://github.com/jplag/JPlag/releases/download/v6.3.0/jplag-6.3.0-jar-with-dependencies.jar", SHA: "5f2c21e8b88ed77134effcb3a5a3ab13d188f6a3e16d401387f7479e92db9aa2", License: "GPL-3.0", Max: 128 << 20, size: 83582176},
			JDK:     jpPackage{Name: "Temurin " + strings.ReplaceAll(r.tag, "%2B", "+"), URL: "https://github.com/adoptium/temurin25-binaries/releases/download/jdk-" + r.tag + "/" + filename, SHA: hash, License: "GPL-2.0 with Classpath Exception", Max: size, size: size},
		})
	}
	return out
}

const jpPlatform = runtime.GOOS + "_" + runtime.GOARCH

func jpLookup(version string) (jpVersion, error) {
	for _, v := range jpCatalog(jpPlatform) {
		if v.Version == version {
			return v, nil
		}
	}
	return jpVersion{}, bad("该平台不支持此查重版本")
}

func jpDownload(q *request, p jpPackage) (io.ReadCloser, error) {
	client := http.Client{Timeout: 8 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 4 || r.URL.Scheme != "https" || (r.URL.Host != "github.com" && r.URL.Host != "release-assets.githubusercontent.com" && r.URL.Host != "objects.githubusercontent.com") {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(q.Context(), http.MethodGet, p.URL, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, bad("官方包下载失败，请重试或离线上传")
	}
	if res.StatusCode != 200 || (res.ContentLength >= 0 && res.ContentLength != p.size) {
		res.Body.Close()
		return nil, bad("官方包下载失败或长度不符")
	}
	return res.Body, nil
}

type jpReceipt struct{ Source, SHA, Tree string }

func jpReadReceipt(dir string, p *jpPackage) jpReceipt {
	var receipt jpReceipt
	b, err := os.ReadFile(filepath.Join(dir, "receipt.json"))
	if err == nil && json.Unmarshal(b, &receipt) == nil && receipt.SHA == p.SHA && (receipt.Source == "download" || receipt.Source == "upload" || receipt.Source == "preset") {
		p.Installed, p.Source = true, receipt.Source
	}
	return receipt
}

// 上传流和官方响应共用相同的字节上限、精确长度和摘要。解包前校验。
func jpInstall(base, kind, source string, p jpPackage, in io.Reader, finish func() error) error {
	target := filepath.Join(base, kind)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return problemError{409, "已安装的程序包禁止覆盖"}
	}
	if err := os.MkdirAll(base, 0700); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(base, ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)
	file := filepath.Join(temp, "tool.jar")
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(in, p.Max+1))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || n > p.Max {
		return bad("读取或写入失败，请检查包大小及可用空间")
	}
	if n != p.size || fmt.Sprintf("%x", h.Sum(nil)) != p.SHA {
		return bad("包大小或 SHA-256 不符，请核对官方版本、平台和架构")
	}
	if finish != nil {
		if err = finish(); err != nil {
			return err
		}
	}
	receipt := jpReceipt{Source: source, SHA: p.SHA}
	if kind == "jdk" {
		home := filepath.Join(temp, "home")
		if err = jpUnpack(file, home, strings.HasSuffix(p.URL, ".zip")); err != nil {
			return err
		}
		if err = os.Remove(file); err != nil {
			return err
		}
		if !jpComplete(home) {
			return bad("缺少完整 JDK 或 jdk.compiler 模块")
		}
		receipt.Tree, err = jpDigest(home)
		if err != nil {
			return err
		}
	}
	if err = os.WriteFile(filepath.Join(temp, "receipt.json"), []byte(encode(receipt)), 0600); err != nil {
		return err
	}
	return os.Rename(temp, target)
}

func jpComplete(home string) bool {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	for _, name := range []string{"bin/java" + ext, "bin/javac" + ext, "lib/modules", "release"} {
		fi, err := os.Lstat(filepath.Join(home, name))
		if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
			return false
		}
	}
	release, err := os.ReadFile(filepath.Join(home, "release"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(release), "\n") {
		if strings.HasPrefix(line, "MODULES=") {
			return strings.Contains(" "+strings.Trim(strings.TrimSpace(line[8:]), "\"")+" ", " jdk.compiler ")
		}
	}
	return false
}

// 文件树按名称、长度与内容绑定，拒绝符号链接和特殊设备。
func jpDigest(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return bad("运行目录包含非常规文件")
		}
		if root != path {
			fmt.Fprintf(h, "%q:%d:", strings.TrimPrefix(path, root), info.Size())
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(h, f)
		return err
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

func jpUnpack(file, home string, windows bool) error {
	budget := int64(768 << 20)
	count := 0
	unpack := func(name string, mode fs.FileMode, size int64, r io.Reader) error {
		count++
		_, path, ok := strings.Cut(name, "/")
		if count > 10000 || !ok || strings.ContainsAny(name, "\\:") || !fs.ValidPath(strings.TrimSuffix(name, "/")) || size < 0 || size > budget {
			return bad("JDK 包路径或大小异常")
		}
		if mode.IsDir() {
			return nil
		}
		if !mode.IsRegular() || !filepath.IsLocal(path) {
			return bad("JDK 包含不支持的文件类型")
		}
		budget -= size
		dst := filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			return err
		}
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444|mode.Perm()&0111)
		if err != nil {
			return err
		}
		n, err := io.Copy(f, io.LimitReader(r, size+1))
		closeErr := f.Close()
		if err != nil || n != size {
			return bad("JDK 解压失败")
		}
		return closeErr
	}
	if windows {
		zipFile, err := zip.OpenReader(file)
		if err != nil {
			return err
		}
		defer zipFile.Close()
		for _, item := range zipFile.File {
			r, err := item.Open()
			if err != nil {
				return err
			}
			err = unpack(item.Name, item.Mode(), int64(item.UncompressedSize64), r)
			r.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	compressed, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer compressed.Close()
	reader := tar.NewReader(compressed)
	// Temurin 的 legal/ 许可文件使用相对链接。只复制目录内普通文件，不创建链接。
	links := map[string]string{}
	for {
		item, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if item.Typeflag == tar.TypeSymlink {
			_, dst, _ := strings.Cut(item.Name, "/")
			src := filepath.Join(filepath.Dir(dst), item.Linkname)
			if len(links) > 1000 || !fs.ValidPath(dst) || !strings.HasPrefix(dst, "legal/") || !strings.HasPrefix(src, "legal/") {
				return bad("JDK 许可文件链接异常")
			}
			links[item.Name] = src
			continue
		}
		if item.Typeflag != tar.TypeDir && item.Typeflag != tar.TypeReg {
			return bad("JDK 存在非常规归档项")
		}
		if err = unpack(item.Name, item.FileInfo().Mode(), item.Size, reader); err != nil {
			return err
		}
	}
	for name, src := range links {
		data, err := os.ReadFile(filepath.Join(home, src))
		if err != nil {
			return err
		}
		if err = unpack(name, 0444, int64(len(data)), strings.NewReader(string(data))); err != nil {
			return err
		}
	}
	return nil
}
