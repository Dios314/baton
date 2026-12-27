// Package httpapi hosts many independent projects in one local process.
package httpapi

import (
	"alwayson/internal/core"
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type Service struct {
	gate       *core.DrainGate
	longWork   bool
	root       string
	agent      core.Agent
	connector  core.Connector
	ctx        context.Context
	stop       context.CancelFunc
	closeOnce  sync.Once
	logDB      *sql.DB
	logWarning sync.Once
	wg         sync.WaitGroup
	mu         sync.RWMutex
	stores     map[string]*core.Store
}

func New(root string, a core.Agent, conn core.Connector, longWork bool) (*Service, error) {
	return NewWithDrain(root, a, conn, longWork, new(core.DrainGate))
}

// NewWithDrain lets the preview and local API share a single daemon gate.
func NewWithDrain(root string, a core.Agent, conn core.Connector, longWork bool, gate *core.DrainGate) (*Service, error) {
	if gate == nil {
		return nil, core.ErrInvalid
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &Service{gate: gate, longWork: longWork, root: root, agent: a, connector: conn, ctx: ctx, stop: stop, stores: map[string]*core.Store{}}
	for _, d := range entries {
		if !d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			continue
		}
		path := filepath.Join(root, d.Name())
		if _, err = os.Stat(filepath.Join(path, ".runtime", "state.sqlite")); os.IsNotExist(err) {
			continue
		}
		p, err := core.Open(path)
		if err != nil {
			s.Close()
			return nil, fmt.Errorf("open %s: %w", d.Name(), err)
		}
		info, err := p.Info()
		if err != nil || info.ID != d.Name() {
			p.Close()
			s.Close()
			return nil, fmt.Errorf("project id mismatch in %s", d.Name())
		}
		s.stores[info.ID] = p
	}
	for _, p := range s.stores {
		s.start(p)
	}
	s.wg.Go(s.pruneLogsLoop)
	return s, nil
}
func (s *Service) start(p *core.Store) {
	p.UseDrainGate(s.gate)
	p.EnableWork(s.longWork)
	s.wg.Go(func() { p.Serve(s.ctx, s.agent, s.connector, nil) })
}
func (s *Service) Close() {
	s.closeOnce.Do(func() {
		// Creators hold mu from the context check through start. After
		// cancellation no more stores or workers can be added.
		s.mu.Lock()
		s.stop()
		s.mu.Unlock()

		s.wg.Wait()
		for _, p := range s.stores {
			p.Close()
		}
		s.closeSystemLogs()
	})
}
func (s *Service) get(id string) (*core.Store, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.stores[id]
	if p == nil {
		return nil, core.ErrMissing
	}
	return p, nil
}
func (s *Service) projects() ([]core.Status, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	all := []core.Status{}
	for _, p := range s.stores {
		info, e := p.Status()
		if e != nil {
			return nil, e
		}
		all = append(all, info)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return all, nil
}

type Create struct {
	ID       string `json:"project_id"`
	Title    string `json:"title"`
	Goal     string `json:"goal"`
	Timezone string `json:"timezone"`
	Agent    string `json:"agent,omitempty"`
}

func (s *Service) agents() []core.AgentInfo {
	if host, ok := s.agent.(core.AgentHost); ok {
		return host.Agents()
	}
	return []core.AgentInfo{{Name: s.agent.Name(), Available: true}}
}
func (s *Service) checkAgent(name string) error {
	for _, v := range s.agents() {
		if v.Name == name {
			if !v.Available {
				return fmt.Errorf("%w: %s is not installed", core.ErrUnavailable, name)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: unsupported agent", core.ErrInvalid)
}

func (s *Service) create(in Create, data []byte) (core.Control, error) {
	if in.Agent != "" {
		if err := s.checkAgent(in.Agent); err != nil {
			return core.Control{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return core.Control{}, core.ErrUnavailable
	}
	var p *core.Store
	var err error
	if data != nil {
		p, err = core.Import(s.root, data)
	} else {
		if in.ID == "" {
			in.ID = core.ID("p")
		}
		if _, ok := s.stores[in.ID]; ok {
			return core.Control{}, core.ErrConflict
		}
		// core.New validates the identifier before opening this directory.
		p, err = core.New(filepath.Join(s.root, in.ID), in.ID, in.Title, in.Goal, in.Timezone)
	}
	if err != nil {
		return core.Control{}, err
	}
	if in.Agent != "" {
		if err = p.SetAgent(in.Agent); err != nil {
			p.Close()
			return core.Control{}, err
		}
	}
	c, err := p.Info()
	if err != nil {
		p.Close()
		return c, err
	}
	s.stores[c.ID] = p
	s.start(p)
	return c, nil
}
