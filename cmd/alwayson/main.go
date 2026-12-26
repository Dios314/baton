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
	"syscall"
	"time"
	_ "time/tzdata"

	"alwayson/internal/agent"
	"alwayson/internal/core"
	"alwayson/internal/httpapi"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	addr := flag.String("addr", "127.0.0.1:8787", "listen IP:port (0.0.0.0 for a trusted LAN demo)")
	data := flag.String("data", "data", "directory containing projects")
	web := flag.String("web", "web/dist", "compiled console directory, empty for API only")
	longWork := flag.Bool("long-work", false, "enable optional checkpointed work")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var a core.Agent = agent.Demo{}
	model, url := os.Getenv("ALWAYSON_MODEL"), os.Getenv("ALWAYSON_CHAT_URL")
	tool := agent.Connector(os.Getenv("ALWAYSON_TOOL_URL"), os.Getenv("ALWAYSON_TOOL_KEY"))
	if model != "" || url != "" {
		if url == "" || model == "" {
			return errors.New("set ALWAYSON_MODEL and ALWAYSON_CHAT_URL together")
		}
		a = agent.Chat{Endpoint: url, Model: model, APIKey: os.Getenv("ALWAYSON_API_KEY"), EnableConnector: tool != nil}
	}
	network, err := listenNetwork(*addr, model == "" && tool == nil)
	if err != nil {
		return err
	}
	if network == "tcp4" {
		log.Printf("LAN demo enabled: anyone able to reach this port can read and change demo projects")
	}
	l, err := net.Listen(network, *addr)
	if err != nil {
		return err
	}
	defer l.Close()
	service, err := httpapi.New(*data, a, tool, *longWork)
	if err != nil {
		return err
	}
	defer service.Close()
	server := http.Server{Handler: service.Handler(*web), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 90 * time.Second}
	result := make(chan error, 1)
	go func() { result <- server.Serve(l) }()
	log.Printf("Always-on Agent http://%s model=%s mode=privileged", l.Addr(), a.Name())
	select {
	case err = <-result:
		return err
	case <-ctx.Done():
		wait, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(wait)
	}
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
