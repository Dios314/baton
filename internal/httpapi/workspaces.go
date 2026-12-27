package httpapi

import (
	"alwayson/internal/core"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

type workspaceBinding struct {
	ID   string `json:"project_id"`
	Path string `json:"path"`
}

type workspaceRequest struct {
	ID    string `json:"project_id"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

func (s *Service) workspaceRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /workspace", func(w http.ResponseWriter, r *http.Request) {
		path, err := s.workspaceDir(r.URL.Query().Get("path"))
		if err != nil {
			write(w, nil, err)
			return
		}
		s.mu.RLock()
		match, err := s.matchWorkspaceLocked(path)
		s.mu.RUnlock()
		if err == nil && match.ID == "" {
			write(w, struct{}{}, nil)
			return
		}
		write(w, match, err)
	})
	api.HandleFunc("POST /workspace", func(w http.ResponseWriter, r *http.Request) {
		in, err := decode[workspaceRequest](r)
		if err != nil {
			write(w, nil, err)
			return
		}
		binding, err := s.createWorkspace(in)
		write(w, binding, err)
	})

	const route = "/projects/{id}/workspace"
	api.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		p, err := s.get(id)
		if err != nil {
			write(w, nil, err)
			return
		}
		// A missing directory must still be visible for recovery and unbinding.
		path, err := p.Workspace()
		write(w, workspaceBinding{id, path}, err)
	})
	api.HandleFunc("PUT "+route, func(w http.ResponseWriter, r *http.Request) {
		in, err := decode[struct {
			Path string `json:"path"`
		}](r)
		if err != nil {
			write(w, nil, err)
			return
		}
		path, err := s.workspaceDir(in.Path)
		if err != nil {
			write(w, nil, err)
			return
		}
		binding, err := s.bindWorkspace(r.PathValue("id"), path)
		write(w, binding, err)
	})
	api.HandleFunc("DELETE "+route, func(w http.ResponseWriter, r *http.Request) {
		binding, err := s.bindWorkspace(r.PathValue("id"), "")
		write(w, binding, err)
	})
}

// Resolve links before comparing directory boundaries, including when the
// service was opened through a relative path or a symlink.
func (s *Service) workspaceDir(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: absolute workspace path required", core.ErrInvalid)
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Dir(path) == path {
		return "", fmt.Errorf("%w: invalid workspace directory", core.ErrInvalid)
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: workspace must be a directory", core.ErrInvalid)
	}
	root, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return "", err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if workspaceContains(root, path) {
		return "", fmt.Errorf("%w: workspace inside project storage", core.ErrInvalid)
	}
	return path, nil
}

func workspaceContains(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// Caller holds s.mu for the whole lookup and any subsequent mutation.
// A nested directory can have its own binding. Callers checking uniqueness
// compare the longest match with the requested directory for equality.
func (s *Service) matchWorkspaceLocked(path string) (workspaceBinding, error) {
	var best workspaceBinding
	for id, p := range s.stores {
		dir, err := p.Workspace()
		if err != nil {
			return workspaceBinding{}, err
		}
		if len(dir) > len(best.Path) && workspaceContains(dir, path) {
			best = workspaceBinding{id, dir}
		}
	}
	return best, nil
}

func (s *Service) bindWorkspace(id, path string) (workspaceBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.stores[id]
	if p == nil {
		return workspaceBinding{}, core.ErrMissing
	}
	if path != "" {
		match, err := s.matchWorkspaceLocked(path)
		if err != nil {
			return workspaceBinding{}, err
		}
		if match.Path == path && match.ID != id {
			return workspaceBinding{}, core.ErrConflict
		}
	}
	return workspaceBinding{id, path}, p.BindWorkspace(path)
}

func (s *Service) createWorkspace(in workspaceRequest) (workspaceBinding, error) {
	path, err := s.workspaceDir(in.Path)
	if err != nil {
		return workspaceBinding{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return workspaceBinding{}, core.ErrUnavailable
	}
	match, err := s.matchWorkspaceLocked(path)
	if err != nil {
		return workspaceBinding{}, err
	}
	if match.Path == path {
		if in.ID != "" && in.ID != match.ID {
			return workspaceBinding{}, core.ErrConflict
		}
		return match, nil
	}
	if in.ID == "" {
		in.ID = core.ID("p")
	}
	if s.stores[in.ID] != nil {
		return workspaceBinding{}, core.ErrConflict
	}
	if in.Title == "" {
		in.Title = filepath.Base(path)
	}
	p, err := s.newWorkspaceStore(in.ID, in.Title, path)
	if err != nil {
		return workspaceBinding{}, err
	}
	s.stores[in.ID] = p
	s.start(p)
	return workspaceBinding{in.ID, path}, nil
}

// Stage under a hidden directory like core.Import. A failed bind must never
// leave a discoverable project, and cleanup only touches our own staging area.
func (s *Service) newWorkspaceStore(id, title, path string) (*core.Store, error) {
	tmp, err := os.MkdirTemp(s.root, ".workspace-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	p, err := core.New(tmp, id, title, "", "")
	if err != nil {
		return nil, err
	}
	bindErr := p.BindWorkspace(path)
	if err = errors.Join(bindErr, p.Close()); err != nil {
		return nil, err
	}
	// core.New has validated the identifier. Reopen after renaming because
	// the store retains its absolute directory.
	dest := filepath.Join(s.root, id)
	if _, err = os.Lstat(dest); err == nil {
		return nil, core.ErrConflict
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	if err = os.Rename(tmp, dest); err != nil {
		return nil, err
	}
	p, err = core.Open(dest)
	if err != nil {
		return nil, errors.Join(err, os.Rename(dest, tmp))
	}
	return p, nil
}
