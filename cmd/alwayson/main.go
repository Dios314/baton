package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"alwayson/internal/agent"
	"alwayson/internal/core"
	"alwayson/internal/httpapi"
)

const defaultLocalAgent = "codebuddy"

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("daemon.failed", "reason", failureReason(err))
		os.Exit(1)
	}
	slog.Info("daemon.stopped")
}

func newLocalHost(name string, timeout time.Duration) (*agent.Host, error) {
	return agent.NewHost(name, timeout)
}
func run() error {
	addr := flag.String("addr", "127.0.0.1:8787", "listen IP:port (0.0.0.0 for a trusted LAN demo)")
	data := flag.String("data", "data", "directory containing projects")
	flag.String("web", "", "deprecated, ignored (API only)")
	longWork := flag.Bool("long-work", false, "enable project task scheduling and legacy work")
	provider := flag.String("agent", "demo", "default session provider: codex, claude, qodercli, codebuddy, agy or demo")
	timeout := flag.Duration("session-timeout", 15*time.Minute, "maximum duration of an external CLI session")
	localData := flag.String("local-agent-data", "", "optional separate root for loopback-only CLI API under /cli, on a demo host")
	localAgent := flag.String("local-agent", defaultLocalAgent, "default session provider for -local-agent-data projects: codex, claude, qodercli, codebuddy or agy")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if os.Getenv("ALWAYSON_CHAT_URL") != "" || os.Getenv("ALWAYSON_MODEL") != "" {
		return errors.New("embedded model loop removed: unset ALWAYSON_CHAT_URL and ALWAYSON_MODEL, select an installed -agent CLI")
	}
	tool := agent.Connector(os.Getenv("ALWAYSON_TOOL_URL"), os.Getenv("ALWAYSON_TOOL_KEY"))
	var a core.Agent = agent.Demo{}
	if *provider != "demo" {
		host, err := agent.NewHost(*provider, *timeout)
		if err != nil {
			return err
		}
		a = host
	}
	network, err := listenNetwork(*addr, *provider == "demo" && tool == nil)
	if err != nil {
		return err
	}
	if *localData != "" {
		if *provider != "demo" {
			return errors.New("-local-agent-data is only supported on a demo host")
		}
		if err := separateRoots(*data, *localData); err != nil {
			return err
		}
	}
	l, err := net.Listen(network, *addr)
	if err != nil {
		return err
	}
	defer l.Close()
	addrLocal := l.Addr().(*net.TCPAddr)
	if host, ok := a.(*agent.Host); ok {
		if err := configureClient(host, "http://"+addrLocal.String()+"/api"); err != nil {
			return err
		}
	}
	gate := new(core.DrainGate)
	service, err := httpapi.NewWithDrain(*data, a, tool, *longWork, gate)
	if err != nil {
		return err
	}
	defer service.Close()
	services := []*httpapi.Service{service}
	handler := service.Handler("")
	if *localData != "" {
		host, err := newLocalHost(*localAgent, *timeout)
		if err != nil {
			return err
		}
		loop := *addrLocal
		if loop.IP.IsUnspecified() {
			loop.IP = net.IPv4(127, 0, 0, 1)
		}
		if err := configureClient(host, "http://"+loop.String()+"/cli/api"); err != nil {
			return err
		}
		local, err := httpapi.NewWithDrain(*localData, host, nil, *longWork, gate)
		if err != nil {
			return err
		}
		defer local.Close()
		services = append(services, local)
		// Include rejections from the outer mux before either service is reached.
		handler = service.LogRequests(withLocalAgents(handler, local.Handler("")))
	}
	server := http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 90 * time.Second}
	result := make(chan error, 1)
	slog.Info("daemon.listening", "url", "http://"+l.Addr().String(), "agent", a.Name(), "mode", "privileged")
	if network == "tcp4" {
		slog.Warn("daemon.lan_demo", "access", "public_demo_read_write")
	}
	for _, s := range services {
		s.EnableSystemLogs()
	}
	go func() { result <- server.Serve(l) }()
	select {
	case err = <-result:
		return err
	case <-ctx.Done():
		wait, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(wait)
	}
}

// A standalone daemon can still use the original file-based protocol.
// An explicit misconfiguration must fail startup instead of silently falling back.
func configureClient(host *agent.Host, api string) error {
	err := host.ConfigureCLI(api)
	if errors.Is(err, agent.ErrNoClient) {
		slog.Warn("daemon.legacy_controls", "reason", "cli_not_found")
		return nil
	}
	return err
}

// Check the resolved locations before either service opens any projects.
func separateRoots(preview, local string) error {
	resolve := func(path string) (string, error) {
		if err := os.MkdirAll(path, 0700); err != nil {
			return "", err
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(abs)
	}
	a, err := resolve(preview)
	if err != nil {
		return err
	}
	b, err := resolve(local)
	if err != nil {
		return err
	}
	ab, err := filepath.Rel(a, b)
	if err != nil {
		return err
	}
	ba, err := filepath.Rel(b, a)
	if err != nil {
		return err
	}
	if filepath.IsLocal(ab) || filepath.IsLocal(ba) {
		return errors.New("CLI projects and demo projects require separate data roots")
	}
	return nil
}

// Keep privileged host integrations on loopback. Explicit IPv4 wildcard
// binding is for an isolated offline preview.
func listenNetwork(addr string, demo bool) (string, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	if net.ParseIP(host).IsLoopback() {
		return "tcp", nil
	}
	if host == "0.0.0.0" && demo {
		return "tcp4", nil
	}
	return "", fmt.Errorf("use a loopback IP, or 0.0.0.0 for demo mode without external integrations")
}

// Keep the LAN preview physically separate from privileged CLI projects.
// Require both a local peer and a local Host. Forwarded headers are ignored.
func withLocalAgents(preview, local http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", preview)
	// Only the privileged CLI entry point controls this shared daemon.
	mux.Handle("/api/daemon/", http.NotFoundHandler())
	restricted := http.StripPrefix("/cli", local)
	mux.HandleFunc("/cli/", func(w http.ResponseWriter, r *http.Request) {
		if !httpapi.LocalRequest(r) {
			http.NotFound(w, r)
			return
		}
		restricted.ServeHTTP(w, r)
	})
	return mux
}

// Values from the OS or provider configuration may contain paths and secrets.
func failureReason(err error) string {
	switch {
	case errors.Is(err, syscall.EADDRINUSE):
		return "address_in_use"
	case errors.Is(err, os.ErrPermission):
		return "permission_denied"
	case errors.Is(err, os.ErrNotExist):
		return "not_found"
	case errors.Is(err, syscall.ENOSPC):
		return "no_space"
	case errors.Is(err, syscall.EWOULDBLOCK):
		return "already_active"
	case errors.Is(err, context.DeadlineExceeded):
		return "shutdown_timeout"
	case errors.Is(err, core.ErrUnavailable):
		return "agent_unavailable"
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return "network_error"
	}
	return "check_configuration_and_storage"
}
