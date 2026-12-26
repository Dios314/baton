package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	imageLimit    = 8 << 20
	maxChatImages = 4
)

var imageIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

type imageInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	Mime   string `json:"mime"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// readImageFile only accepts a regular local file with a supported image
// signature and bounded size. It never reads stdin or special files.
func readImageFile(name string) ([]byte, string, error) {
	if name == "-" {
		return nil, "", fmt.Errorf("图片需要本地普通文件，%w", errUsage)
	}
	info, err := os.Lstat(name)
	if err != nil {
		return nil, "", errors.New("无法读取图片文件")
	}
	if !info.Mode().IsRegular() {
		return nil, "", errors.New("图片必须是普通文件")
	}
	if info.Size() > imageLimit {
		return nil, "", fmt.Errorf("图片不能超过 %d MiB", imageLimit>>20)
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, "", errors.New("无法读取图片文件")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, imageLimit+1))
	if err != nil {
		return nil, "", errors.New("读取图片文件失败")
	}
	if int64(len(data)) > imageLimit {
		return nil, "", fmt.Errorf("图片不能超过 %d MiB", imageLimit>>20)
	}
	mime := imageMime(data)
	if mime == "" {
		return nil, "", errors.New("仅支持 PNG、JPEG、GIF 或 WebP 图片")
	}
	return data, mime, nil
}

func imageMime(b []byte) string {
	switch {
	case len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff:
		return "image/jpeg"
	case len(b) >= 6 && (string(b[:6]) == "GIF87a" || string(b[:6]) == "GIF89a"):
		return "image/gif"
	case len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}

func imageDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// putImage uploads raw bytes and returns the validated metadata plus the raw
// response body so callers can echo it unchanged.
func (c *client) putImage(project, name string, data []byte, mime string) (imageInfo, []byte, error) {
	var info imageInfo
	want := imageDigest(data)
	query := url.Values{}
	query.Set("name", name)
	r, err := c.request(context.Background(), "POST", "/projects/"+project+"/images?"+query.Encode(), binaryBody{data: data, mime: mime})
	if err != nil {
		return info, nil, err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, jsonLimit+1))
	if err != nil || int64(len(raw)) > jsonLimit || !utf8.Valid(raw) || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return info, nil, errors.New("未收到完整有效的图片信息")
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, nil, errors.New("未收到完整有效的图片信息")
	}
	if !imageIDPattern.MatchString(info.ID) || info.ID != want {
		return info, nil, errors.New("图片上传回执 ID 校验失败")
	}
	return info, raw, nil
}

func imageUploadArgs(args []string) (string, string, error) {
	if len(args) == 1 && env("PROJECT_ID") != "" {
		args = []string{env("PROJECT_ID"), args[0]}
	}
	if len(args) != 2 || !idPattern.MatchString(args[0]) || args[1] == "" {
		return "", "", errUsage
	}
	return args[0], args[1], nil
}

func (c *client) imageUpload(args []string) error {
	project, file, err := imageUploadArgs(args)
	if err != nil {
		return err
	}
	data, mime, err := readImageFile(file)
	if err != nil {
		return err
	}
	_, raw, err := c.putImage(project, filepath.Base(file), data, mime)
	if err != nil {
		return err
	}
	if _, err := c.out.Write(raw); err != nil {
		return errors.New("写入输出失败")
	}
	return nil
}

func imageListArgs(args []string) (string, error) {
	if len(args) == 0 {
		if project := env("PROJECT_ID"); idPattern.MatchString(project) {
			return project, nil
		}
		return "", fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
	}
	if len(args) == 1 && idPattern.MatchString(args[0]) {
		return args[0], nil
	}
	return "", errUsage
}

func (c *client) imageList(args []string) error {
	project, err := imageListArgs(args)
	if err != nil {
		return err
	}
	return c.send("GET", "/projects/"+project+"/images", nil)
}

func imageDownloadArgs(args []string) (project, id, out string, err error) {
	var rest []string
	if len(args) > 0 && !imageIDPattern.MatchString(args[0]) {
		project, rest = args[0], args[1:]
		if !idPattern.MatchString(project) {
			return "", "", "", errUsage
		}
	} else {
		project, rest = env("PROJECT_ID"), args
		if !idPattern.MatchString(project) {
			return "", "", "", fmt.Errorf("需要项目 ID 或有效的会话环境，%w", errUsage)
		}
	}
	if len(rest) == 0 || !imageIDPattern.MatchString(rest[0]) {
		return "", "", "", errUsage
	}
	id = rest[0]
	f := flags()
	outFlag := f.String("out", "", "")
	if err = parse(f, rest[1:]); err != nil {
		return "", "", "", err
	}
	if *outFlag == "" || *outFlag == "-" || strings.TrimSpace(*outFlag) == "" {
		return "", "", "", fmt.Errorf("--out 需要非终端输出文件，%w", errUsage)
	}
	return project, id, *outFlag, nil
}

func (c *client) imageDownload(args []string) error {
	project, id, out, err := imageDownloadArgs(args)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(out); err == nil {
		return errors.New("输出文件已存在，拒绝覆盖")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return errors.New("无法检查输出文件")
	}
	r, err := c.request(context.Background(), "GET", "/projects/"+project+"/images/"+id, nil)
	if err != nil {
		return err
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, imageLimit+1))
	if err != nil {
		return errors.New("读取图片失败")
	}
	if int64(len(data)) > imageLimit {
		return fmt.Errorf("图片不能超过 %d MiB", imageLimit>>20)
	}
	if imageDigest(data) != id {
		return errors.New("下载图片摘要校验失败")
	}
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return errors.New("输出文件已存在，拒绝覆盖")
		}
		return errors.New("无法创建输出文件")
	}
	n, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil || cerr != nil || n != len(data) {
		os.Remove(out)
		return errors.New("写入输出文件失败")
	}
	return nil
}
