package httpapi

import (
	"alwayson/internal/core"
	"fmt"
	"io"
	"net/http"
)

// Image bodies never go through the JSON event log or the text material API.
func (s *Service) imageRoutes(api *http.ServeMux) {
	const base = "/projects/{id}/images"
	api.HandleFunc("POST "+base, func(w http.ResponseWriter, r *http.Request) {
		p, err := s.get(r.PathValue("id"))
		if err != nil {
			write(w, nil, err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(r.Body, core.MaxImageBytes+1))
		if err != nil || len(data) > core.MaxImageBytes {
			write(w, nil, fmt.Errorf("%w: image limit 8 MiB", core.ErrInvalid))
			return
		}
		img, err := p.PutImage(r.URL.Query().Get("name"), data)
		write(w, img, err)
	})
	api.HandleFunc("GET "+base, func(w http.ResponseWriter, r *http.Request) {
		p, err := s.get(r.PathValue("id"))
		if err != nil {
			write(w, nil, err)
			return
		}
		images, err := p.Images()
		write(w, images, err)
	})
	api.HandleFunc("GET "+base+"/{image}", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.get(r.PathValue("id"))
		if err != nil {
			write(w, nil, err)
			return
		}
		meta, data, err := p.Image(r.PathValue("image"))
		if err != nil {
			write(w, nil, err)
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", meta.MIME)
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		w.Header().Set("ETag", fmt.Sprintf("%q", meta.ID))
		_, _ = w.Write(data)
	})
}
