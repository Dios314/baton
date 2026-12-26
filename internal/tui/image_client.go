package tui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"alwayson/internal/core"
)

var imageID = regexp.MustCompile("^[0-9a-f]{64}$")

func imageHash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func (c client) imageRequest(method, path string, data []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, c.base+"/api"+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if method == "POST" {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	httpClient := *c.http
	httpClient.Timeout = 30 * time.Second
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if res.StatusCode == 404 {
			return nil, errors.New("未找到图片或后端未启用图片功能")
		}
		return nil, fmt.Errorf("图片请求失败，HTTP %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, core.MaxImageBytes+1))
	if err != nil || len(body) > core.MaxImageBytes {
		return nil, errors.New("图片读取失败或超过 8 MiB")
	}
	return body, nil
}

type imagePost struct {
	chat  core.ChatInput
	files []pendingImage
}

// A retry resends identical bytes, IDs and Chat key even if local files change.
func (c client) postImages(loc location, op imagePost) error {
	msg := op.chat
	for _, f := range op.files {
		raw, err := c.imageRequest("POST", loc.path("images?name="+url.QueryEscape(f.Name)), f.Data)
		if err != nil {
			return err
		}
		var meta core.Image
		if json.Unmarshal(raw, &meta) != nil || meta.ID != imageHash(f.Data) {
			return errors.New("图片上传校验失败")
		}
		msg.Images = append(msg.Images, meta.ID)
	}
	return c.do(context.Background(), "POST", loc.path("chat"), msg, nil)
}

func (c client) loadImage(loc location, id string) (image.Image, error) {
	if !imageID.MatchString(id) {
		return nil, errors.New("无效图片 ID")
	}
	raw, err := c.imageRequest("GET", loc.path("images/"+id), nil)
	if err != nil {
		return nil, err
	}
	if imageHash(raw) != id {
		return nil, errors.New("图片校验失败")
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > core.MaxImagePixels/cfg.Height {
		return nil, errors.New("图片格式或尺寸无效")
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	return img, err
}
