package httpapi

import (
	"alwayson/internal/core"
	"net"
	"net/http"
	"net/url"
)

// LocalRequest checks the transport peer and Host, never forwarded headers.
func LocalRequest(r *http.Request) bool {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(peer).IsLoopback() {
		return false
	}
	host := (&url.URL{Host: r.Host}).Hostname()
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

func (s *Service) drainRoutes(api *http.ServeMux) {
	handle := func(pattern string, action func() core.DrainStatus) {
		api.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !LocalRequest(r) {
				http.NotFound(w, r)
				return
			}
			write(w, action(), nil)
		})
	}
	handle("GET /daemon/drain", s.gate.Status)
	handle("POST /daemon/drain", func() core.DrainStatus { return s.gate.SetDraining(true) })
	handle("POST /daemon/resume", func() core.DrainStatus { return s.gate.SetDraining(false) })
}
