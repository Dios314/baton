// baton 是接力的命令行客户端，兼容 ao。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"alwayson/internal/tui"
)

const (
	defaultAPI = "http://127.0.0.1:8787/cli/api"
	fileLimit  = 2 << 20
	jsonLimit  = 4 << 20
)

type object map[string]any

// privateRequest 与 object 编码相同，出错时只显示状态码，避免服务端回显明文。
type privateRequest object

// privateRead 同样只显示状态码，GET 不发送请求体。
type privateRead struct{}

type binaryBody struct {
	data []byte
	mime string
}

type client struct {
	base string
	in   io.Reader
	out  io.Writer
	diag io.Writer
	http *http.Client
}

func main() {
	if tui.DiagramWorker(os.Args[1:]) {
		return
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func env(name string) string {
	if v := os.Getenv("BATON_" + name); v != "" {
		return v
	}
	return os.Getenv("AO_" + name)
}

func run(args []string, in io.Reader, out, diag io.Writer) int {
	base := env("API")
	if base == "" {
		base = defaultAPI
	}
	f := flags()
	f.StringVar(&base, "api", base, "")
	parseErr := f.Parse(args)
	// After an explicit end of options, even --help is literal input.
	if n := len(args); n > 0 && (args[n-1] == "--help" || args[n-1] == "-h") && !slices.Contains(f.Args(), "--") {
		if f.Arg(0) == "logs" {
			fmt.Fprint(out, logsHelp)
			return 0
		}
		fmt.Fprint(out, help, drainHelp)
		return 0
	}
	if parseErr != nil {
		fmt.Fprintln(diag, "请用 baton --help 查看用法")
		return 2
	}
	u, ok := parseAPI(base)
	if !ok {
		fmt.Fprintln(diag, "baton 需要完整的 HTTP(S) API 地址，不含凭据、查询或片段")
		return 2
	}
	auto := env("API") == "" && !specified(f, "api")
	if f.Arg(0) == "daemon" && f.Arg(1) == "upgrade" {
		return upgradeCLI(f.Args()[2:], out, diag, !auto)
	}
	// 每个请求独占一个 HTTP/1 连接，避免复用连接或 HTTP/2 流重试导致写入重放。
	if f.NArg() == 0 || f.Arg(0) == "resume" {
		return terminalUI(base, f.Args(), in, out, diag, auto)
	}
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	c := &client{
		base: strings.TrimRight(u.String(), "/"),
		in:   in,
		out:  out,
		diag: diag,
		http: &http.Client{
			Timeout:       60 * time.Second,
			Transport:     &http.Transport{Protocols: &protocols, DisableKeepAlives: true, DisableCompression: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	var err error
	if f.Arg(0) == "daemon" {
		err = c.daemonCommand(f.Args()[1:], specified(f, "api") || base != defaultAPI)
	} else {
		err = c.dispatch(f.Args(), auto)
	}
	if err != nil {
		fmt.Fprintln(diag, "baton", err)
		if errors.Is(err, errUsage) {
			return 2
		}
		return 1
	}
	return 0
}

func parseAPI(base string) (*url.URL, bool) {
	u, err := url.Parse(base)
	return u, err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
}

var errUsage = errors.New("参数有误，请查看 baton --help")

func flags() *flag.FlagSet {
	f := flag.NewFlagSet("baton", flag.ContinueOnError)
	// flag 的默认错误可能包含用户提供的值。
	f.SetOutput(io.Discard)
	return f
}

func parse(f *flag.FlagSet, args []string) error {
	if f.Parse(args) != nil || f.NArg() != 0 {
		return errUsage
	}
	return checkFlagValues(f)
}

func checkFlagValues(f *flag.FlagSet) error {
	var err error
	f.Visit(func(v *flag.Flag) {
		if strings.TrimSpace(v.Value.String()) == "" {
			err = fmt.Errorf("--%s 不能为空，%w", v.Name, errUsage)
		}
	})
	return err
}

func specified(f *flag.FlagSet, name string) bool {
	found := false
	f.Visit(func(v *flag.Flag) { found = found || v.Name == name })
	return found
}

func (c *client) open(name string) (io.ReadCloser, error) {
	if name == "-" {
		return io.NopCloser(c.in), nil
	}
	r, err := os.Open(name)
	if err != nil {
		return nil, errors.New("无法打开输入文件")
	}
	return r, nil
}

func (c *client) readText(name string, limit int64) ([]byte, error) {
	r, err := c.open(name)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, errors.New("读取输入失败")
	}
	if int64(len(b)) > limit || !utf8.Valid(b) {
		return nil, fmt.Errorf("输入必须是最多 %d MiB 的 UTF-8 文本", limit>>20)
	}
	return b, nil
}

func (c *client) jsonArg(arg string) (json.RawMessage, error) {
	var b []byte
	if arg == "-" || strings.HasPrefix(arg, "@") {
		var err error
		b, err = c.readText(strings.TrimPrefix(arg, "@"), jsonLimit)
		if err != nil {
			return nil, err
		}
	} else {
		b = []byte(arg)
	}
	if len(b) > jsonLimit || !utf8.Valid(b) || !json.Valid(b) {
		return nil, errors.New("需要有效的 UTF-8 JSON，最多 4 MiB")
	}
	return b, nil
}

// 只显示简短的 error 文本，避免把服务端返回的对象、凭据或脚本内容写到诊断流。
var sensitive = regexp.MustCompile(`(?i)authorization|bearer|cookie|password|passwd|secret|token|api[-_ ]?key|private[-_ ]?key|credential|` +
	`payload|content|stdout|stderr|receipt|goal|instruction|session_id|密码|密钥|令牌|凭据|://|[={}\x00-\x1f\x7f]`)

func detail(msg string) string {
	msg = strings.TrimSpace(msg)
	if msg == "" || len(msg) > 512 || sensitive.MatchString(msg) {
		return ""
	}
	return "，" + msg
}

var requestID = regexp.MustCompile("^req-[0-9a-f]{24}$")

// path 始终相对于完整 API 前缀。禁止绝对地址和跳出前缀的路径。
func (c *client) request(ctx context.Context, method, path string, data any) (io.ReadCloser, error) {
	u, err := url.ParseRequestURI(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(u.Path, "//") ||
		strings.ContainsAny(u.Path, `\`) || strings.Contains(path, "#") {
		return nil, fmt.Errorf("API 路径应以单个 / 开头且不含片段，%w", errUsage)
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == ".." || part == "." {
			return nil, fmt.Errorf("API 路径不能含相对目录，%w", errUsage)
		}
	}

	var body io.Reader
	mime := "application/json"
	switch v := data.(type) {
	case nil, privateRead:
	case io.Reader: // ZIP 流由 importZIP 关闭。
		body, mime = io.NopCloser(v), "application/zip"
	case binaryBody:
		body, mime = bytes.NewReader(v.data), v.mime
	case json.RawMessage:
		body = bytes.NewReader(v)
	default:
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if enc.Encode(v) != nil || buf.Len() > jsonLimit {
			return nil, errors.New("无法编码请求或 JSON 超过 4 MiB")
		}
		body = &buf
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, fmt.Errorf("无效的 HTTP 方法或路径，%w", errUsage)
	}
	req.GetBody = nil
	if body != nil {
		req.Header.Set("Content-Type", mime)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("HTTP 请求超时")
		}
		return nil, errors.New("HTTP 请求失败，请检查 API 地址和连接")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		var ref string
		if id := resp.Header.Get("X-Request-ID"); c.localAPI() && requestID.MatchString(id) {
			ref = " [request_id=" + id + "]"
		}
		switch data.(type) {
		case privateRequest, privateRead:
			return nil, fmt.Errorf("HTTP %d%s", resp.StatusCode, ref)
		}
		var problem struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&problem)
		return nil, fmt.Errorf("HTTP %d%s%s", resp.StatusCode, detail(problem.Error), ref)
	}
	return resp.Body, nil
}

func (c *client) send(method, path string, data any) error {
	r, err := c.request(context.Background(), method, path, data)
	if err != nil {
		return err
	}
	defer r.Close()
	if _, err := io.Copy(c.out, r); err != nil {
		return errors.New("传输响应失败")
	}
	return nil
}

// 等待流程需要检查 JSON 字段，同时保留服务端原始运行详情。
func (c *client) readJSON(ctx context.Context, method, path string, data, dst any) ([]byte, error) {
	r, err := c.request(ctx, method, path, data)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil || !bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) || !utf8.Valid(b) || json.Unmarshal(b, dst) != nil {
		return nil, errors.New("未收到完整有效的 JSON 对象")
	}
	return b, nil
}

func (c *client) api(args []string) error {
	if len(args) < 2 || len(args) > 3 || args[0] == "" {
		return errUsage
	}
	method, path := strings.ToUpper(args[0]), args[1]
	route, _, _ := strings.Cut(path, "?")
	if method == "POST" && route == "/imports" {
		if len(args) != 3 || (args[2] != "-" && !strings.HasPrefix(args[2], "@")) {
			return fmt.Errorf("快照导入需要 - 或 @文件，%w", errUsage)
		}
		return c.importZIP(path, strings.TrimPrefix(args[2], "@"))
	}
	if len(args) == 2 {
		return c.send(method, path, nil)
	}
	b, err := c.jsonArg(args[2])
	if err != nil {
		return err
	}
	return c.send(method, path, b)
}

func (c *client) importZIP(path, name string) error {
	r, err := c.open(name)
	if err != nil {
		return err
	}
	defer r.Close()
	return c.send("POST", path, r)
}
