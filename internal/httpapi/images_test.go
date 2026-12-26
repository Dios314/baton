package httpapi

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"testing"
	"time"

	"alwayson/internal/core"
)

func TestImageRoundTripHTTP(t *testing.T) {
	host := &apiHost{infos: apiChatInfos(), fn: func(in core.Turn, tools *core.Tools) (core.Output, error) {
		return core.Output{Outcome: "send", Message: "seen"}, nil
	}}
	srv, _, closeHost := serveAgent(t, t.TempDir(), host)
	defer closeHost()
	api := srv.URL + "/api"
	if read[map[string]any](t, api+"/health")["images"] != true {
		t.Fatal("no image support")
	}
	for _, id := range []string{"view", "other"} {
		req(t, "POST", api+"/projects", Create{ID: id, Title: id}, 200)
	}
	project := api + "/projects/view"
	upload := project + "/images?name=" + url.QueryEscape("示例 1.png")
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 3, 7))); err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{data.Bytes()[:32], []byte("invalid"), make([]byte, core.MaxImageBytes+1)} {
		if status, _ := rawReq(t, "POST", upload, raw, nil); status != 400 {
			t.Fatal("accepted invalid image", status)
		}
	}
	if status, _ := rawReq(t, "POST", project+"/images?name=..%2Fescape", data.Bytes(), nil); status != 400 {
		t.Fatal(status)
	}
	status, body := rawReq(t, "POST", upload, data.Bytes(), map[string]string{"Content-Type": "image/png"})
	var im core.Image
	if status != 200 || json.Unmarshal(body, &im) != nil || im.Name != "示例 1.png" || im.Width != 3 || im.Height != 7 || im.MIME != "image/png" {
		t.Fatalf("upload %d %s", status, body)
	}
	if list := read[[]core.Image](t, project+"/images"); len(list) != 1 || list[0] != im {
		t.Fatal(list)
	}
	res, err := http.Get(project + "/images/" + im.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	got, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/png" || res.Header.Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(got, data.Bytes()) {
		t.Fatal("download", res.Status, err)
	}
	if status, _ := rawReq(t, "GET", api+"/projects/other/images/"+im.ID, nil, nil); status != 404 {
		t.Fatal("cross-project read", status)
	}
	msg := core.ChatInput{Images: []string{im.ID}, Key: "photo"}
	req(t, "POST", api+"/projects/other/chat", msg, 404)
	req(t, "POST", project+"/chat", msg, 200)
	req(t, "POST", project+"/chat", msg, 200)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		th := read[core.Thread](t, project+"/threads/chat")
		if len(th.Messages) == 1 {
			if len(th.Events) != 1 || len(th.Events[0].Images) != 1 || th.Events[0].Images[0] != im {
				t.Fatal("invalid thread", th)
			}
			turn := host.last()
			if len(turn.Event.Images) != 1 || turn.Event.Images[0] != im || len(turn.Images) != 1 || turn.Images[0] != im {
				t.Fatal("turn lost image")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("image-only chat not delivered")
}
