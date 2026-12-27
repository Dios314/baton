package httpapi

import (
	"alwayson/internal/core"
	"errors"
	"os"
	"testing"
	"time"
)

func TestServiceCreateAfterClose(t *testing.T) {
	source, err := core.New(t.TempDir(), "imported", "Imported", "", "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := source.Export()
	if err = errors.Join(err, source.Close()); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	s, _ := workspaceAPI(t, root)
	s.Close()
	if _, err := s.create(Create{ID: "late", Title: "Late"}, nil); !errors.Is(err, core.ErrUnavailable) {
		t.Errorf("create after close: %v", err)
	}
	if _, err := s.create(Create{}, data); !errors.Is(err, core.ErrUnavailable) {
		t.Errorf("import after close: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("unexpected project data: %v, %v", entries, err)
	}
}

func TestServiceConcurrentClose(t *testing.T) {
	root := t.TempDir()
	s, _ := workspaceAPI(t, root)
	if _, err := s.create(Create{ID: "existing", Title: "Existing"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.createWorkspace(workspaceRequest{ID: "bound", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}

	// Keep shutdown in Wait while both creation paths try to take s.mu.
	s.wg.Add(1)
	closed := make(chan struct{}, 2)
	for range 2 {
		go func() {
			s.Close()
			closed <- struct{}{}
		}()
	}
	timeout := time.After(5 * time.Second)
	func() {
		defer s.wg.Done()
		select {
		case <-s.ctx.Done():
		case <-timeout:
			t.Fatal("Close did not cancel workers")
		}
		path := t.TempDir()
		results := make(chan error, 2)
		go func() {
			_, err := s.create(Create{ID: "late", Title: "Late"}, nil)
			results <- err
			_, err = s.createWorkspace(workspaceRequest{ID: "later", Path: path})
			results <- err
		}()
		for range 2 {
			select {
			case err := <-results:
				if !errors.Is(err, core.ErrUnavailable) {
					t.Errorf("creation during close: %v", err)
				}
			case <-closed:
				t.Fatal("Close returned before workers exited")
			case <-timeout:
				t.Fatal("creation blocked by Close")
			}
		}
	}()
	for range 2 {
		select {
		case <-closed:
		case <-timeout:
			t.Fatal("Close did not finish")
		}
	}
	reopened, _ := workspaceAPI(t, root)
	if projects, err := reopened.projects(); err != nil || len(projects) != 2 || projects[0].ID != "bound" || projects[1].ID != "existing" {
		t.Fatalf("reopened projects: %v, %v", projects, err)
	}
}
