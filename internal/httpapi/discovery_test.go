package httpapi

import (
	"alwayson/internal/core"
	"context"
	"net/http"
	"sync/atomic"
	"testing"
)

type discoveryFixture struct {
	*apiHost
	calls atomic.Int32
}

func (h *discoveryFixture) Discover(ctx context.Context, kind, provider string) ([]core.Capability, error) {
	h.calls.Add(1)
	if provider != "codex" {
		return nil, core.ErrInvalid
	}
	return []core.Capability{{AgentInfo: h.infos[0], Source: kind}}, nil
}
func TestDiscoveryAPIExplicitOnly(t *testing.T) {
	h := &discoveryFixture{apiHost: &apiHost{infos: apiChatInfos()}}
	srv, _, done := serveAgent(t, t.TempDir(), h)
	defer done()
	api := srv.URL + "/api"
	for range 2 {
		if !read[map[string]any](t, api+"/health")["discovery"].(bool) {
			t.Fatal("no discovery")
		}
		read[[]core.AgentInfo](t, api+"/agents")
	}
	if h.calls.Load() != 0 {
		t.Fatal("poll started CLI")
	}
	for _, kind := range []string{"models", "quota"} {
		res, err := http.Get(api + "/agents/" + kind + "?provider=codex")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal(res.StatusCode, res.Header)
		}
		req(t, "GET", api+"/agents/"+kind+"?provider=other", nil, 400)
	}
	if h.calls.Load() != 4 {
		t.Fatal(h.calls.Load())
	}
}
