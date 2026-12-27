package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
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
	if err := run(); err != nil {
		log.Fatal(err)
	}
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
	if network == "tcp4" {
		log.Printf("LAN demo enabled: anyone able to reach this port can read and change demo projects")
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
	service, err := httpapi.New(*data, a, tool, *longWork)
	if err != nil {
		return err
	}
	defer service.Close()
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
		local, err := httpapi.New(*localData, host, nil, *longWork)
		if err != nil {
			return err
		}
		defer local.Close()
		handler = withLocalAgents(handler, local.Handler(""))
	}
	server := http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 90 * time.Second}
	result := make(chan error, 1)
	go func() { result <- server.Serve(l) }()
	log.Printf("Baton（接力） http://%s agent=%s mode=privileged", l.Addr(), a.Name())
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
		log.Printf("Baton: %v. Using legacy .alwayson control files without session CLI or Skill", err)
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
	restricted := http.StripPrefix("/cli", local)
	mux.HandleFunc("/cli/", func(w http.ResponseWriter, r *http.Request) {
		peer, _, err := net.SplitHostPort(r.RemoteAddr)
		host, _, e := net.SplitHostPort(r.Host)
		if e != nil {
			host = r.Host
		}
		if err != nil || !net.ParseIP(peer).IsLoopback() || (!net.ParseIP(host).IsLoopback() && host != "localhost") {
			http.NotFound(w, r)
			return
		}
		restricted.ServeHTTP(w, r)
	})
	return mux
}
