// Command baton-chat serves the locally built Chat page and its same-origin API.
package main

import (
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultAPI = "http://127.0.0.1:8787/cli/api"

func main() {
	base := os.Getenv("BATON_API")
	if base == "" {
		base = defaultAPI
	}
	addr := flag.String("addr", "127.0.0.1:8790", "本机监听地址")
	dist := flag.String("dist", "chat-ui/dist", "Chat 页面构建目录")
	api := flag.String("api", base, "本机 Baton API 地址")
	flag.Parse()
	if err := run(*addr, *dist, *api); err != nil {
		fmt.Fprintln(os.Stderr, "baton-chat:", err)
		os.Exit(1)
	}
}

// Pin localhost to loopback without consulting DNS. Only the listener may use port 0.
func localAddr(addr string, listen bool) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	n, perr := strconv.ParseUint(port, 10, 16)
	if err != nil || !ip.IsLoopback() || perr != nil || (!listen && n == 0) {
		return "", errors.New("需要回环 IP 和有效端口")
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(int(n))), nil
}

func apiBase(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(raw, "/"))
	if err != nil || u.Scheme != "http" || u.User != nil || strings.ContainsAny(raw, "?#") ||
		u.RawPath != "" || (u.Path != "/api" && u.Path != "/cli/api") {
		return "", errors.New("-api 需要本机 HTTP 地址，路径为 /cli/api 或 /api")
	}
	if u.Port() == "" && !strings.HasSuffix(u.Host, ":") {
		u.Host = net.JoinHostPort(u.Hostname(), "80")
	}
	host, err := localAddr(u.Host, false)
	if err != nil {
		return "", err
	}
	return "http://" + host + u.Path, nil
}

func run(addr, dist, api string) error {
	addr, err := localAddr(addr, true)
	if err != nil {
		return err
	}
	base, err := apiBase(api)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dist)
	if err != nil {
		return err
	}
	defer root.Close()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	host := strings.TrimSuffix(ln.Addr().String(), ":80")
	server := &http.Server{
		Handler:           newChatHandler(host, root, base),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      90 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	fmt.Fprintln(os.Stderr, "请在浏览器打开 http://"+host)
	return server.Serve(ln)
}
