package httpapi

import (
	"alwayson/internal/core"
	"context"
	"net/http"
)

type discoveryHost interface {
	Discover(context.Context, string, string) ([]core.Capability, error)
}

func discoveryRoutes(api *http.ServeMux, h discoveryHost) {
	for _, kind := range []string{"models", "quota"} {
		api.HandleFunc("GET /agents/"+kind, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			data, err := h.Discover(r.Context(), kind, r.URL.Query().Get("provider"))
			write(w, data, err)
		})
	}
}
