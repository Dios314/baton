package httpapi

import (
	"alwayson/internal/core"
	"net/http"
	"sort"
)

// chatSessionRoutes exposes the read-only chat session summaries. They are
// registered only for an agent host.
func (s *Service) chatSessionRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /chat/sessions", func(w http.ResponseWriter, r *http.Request) {
		sessions, err := s.allChatSessions()
		write(w, sessions, err)
	})
	api.HandleFunc("GET /projects/{id}/chat/sessions", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.get(r.PathValue("id"))
		if err != nil {
			write(w, nil, err)
			return
		}
		sessions, err := p.ChatSessions()
		if err != nil {
			write(w, nil, err)
			return
		}
		if sessions == nil {
			sessions = []core.ChatSession{}
		}
		write(w, sessions, nil)
	})
	api.HandleFunc("GET /projects/{id}/chat/sessions/{thread}", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.get(r.PathValue("id"))
		if err != nil {
			write(w, nil, err)
			return
		}
		session, err := p.ChatSession(r.PathValue("thread"))
		write(w, session, err)
	})
}

// allChatSessions snapshots the store pointers under the service lock and
// queries each store without holding it.
func (s *Service) allChatSessions() ([]core.ChatSession, error) {
	s.mu.RLock()
	stores := make([]*core.Store, 0, len(s.stores))
	for _, p := range s.stores {
		stores = append(stores, p)
	}
	s.mu.RUnlock()
	all := []core.ChatSession{}
	for _, p := range stores {
		sessions, err := p.ChatSessions()
		if err != nil {
			return nil, err
		}
		all = append(all, sessions...)
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if !a.Updated.Equal(b.Updated) {
			return a.Updated.After(b.Updated)
		}
		if a.ProjectID != b.ProjectID {
			return a.ProjectID < b.ProjectID
		}
		return a.Thread < b.Thread
	})
	return all, nil
}
