package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"alwayson/internal/core"
)

func request(ctx context.Context, url, key, opID string, body any) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if len(b) > 4<<20 {
		return nil, fmt.Errorf("tool request exceeds 4 MiB")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if opID != "" {
		req.Header.Set("Idempotency-Key", opID)
	}
	client := http.Client{Timeout: 90 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("host endpoint unavailable: %T", err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("host HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, core.MaxFile+1))
	if len(data) > core.MaxFile {
		return nil, fmt.Errorf("response too large")
	}
	return data, err
}
func Connector(endpoint, key string) core.Connector {
	if endpoint == "" {
		return nil
	}
	return func(ctx context.Context, op core.Operation) (string, error) {
		b, err := request(ctx, endpoint, key, op.ID, op)
		if err != nil {
			return "", err
		}
		if len(bytes.TrimSpace(b)) == 0 {
			return "", fmt.Errorf("missing receipt")
		}
		return string(b), nil
	}
}
