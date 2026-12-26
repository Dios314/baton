package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func testMCPDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".alwayson"), 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func testMCPServers() map[string]mcpServer {
	return map[string]mcpServer{
		"local_fs-1": {
			Type:    "stdio",
			Command: "npx",
			Args:    []string{"-y", "server-fs"},
			Env:     map[string]string{"API_TOKEN": "secret-mcp-value"},
		},
		"remote-http": {
			Type:    "http",
			URL:     "https://mcp.example.test/v1",
			Headers: map[string]string{"Authorization": "Bearer secret-mcp-value"},
		},
	}
}

func checkMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %04o, want %04o", path, got, want)
	}
}

func TestMCPArgsEmptyServersUnchanged(t *testing.T) {
	env := []string{"HOME=/fake/home", "PATH=/bin", "KEEP=1"}
	for _, provider := range []string{"claude", "codebuddy", "qodercli", "agy", "codex", "unknown"} {
		for _, servers := range []map[string]mcpServer{nil, {}} {
			dir := testMCPDir(t)
			args, child, err := mcpArgs(dir, provider, env, servers)
			if err != nil {
				t.Fatalf("%s: %v", provider, err)
			}
			if len(args) != 0 || !reflect.DeepEqual(child, env) {
				t.Fatalf("%s: args=%v child=%v", provider, args, child)
			}
			entries, err := os.ReadDir(filepath.Join(dir, ".alwayson"))
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("%s created MCP files for empty servers: %v", provider, entries)
			}
		}
	}
}

func TestMCPArgsJSONProviders(t *testing.T) {
	servers := testMCPServers()
	env := []string{"HOME=/fake/home", "A=B"}
	for _, provider := range []string{"claude", "codebuddy", "qodercli"} {
		t.Run(provider, func(t *testing.T) {
			dir := testMCPDir(t)
			args, child, err := mcpArgs(dir, provider, env, servers)
			if err != nil {
				t.Fatal(err)
			}
			if len(args) != 2 || args[0] != "--mcp-config" || !filepath.IsAbs(args[1]) {
				t.Fatalf("args = %v", args)
			}
			if strings.Contains(strings.Join(args, " "), "secret-mcp-value") {
				t.Fatal("credential leaked into argv")
			}
			for _, arg := range args {
				if strings.Contains(arg, "strict") {
					t.Fatalf("strict flag must not be set: %v", args)
				}
			}
			if !reflect.DeepEqual(child, env) {
				t.Fatalf("child env changed: %v", child)
			}
			path := args[1]
			if !strings.HasPrefix(path, dir+string(os.PathSeparator)) {
				t.Fatalf("config path %s not under session dir %s", path, dir)
			}
			checkMode(t, path, 0600)
			checkMode(t, filepath.Dir(path), 0700)

			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var doc struct {
				MCPServers map[string]mcpServer `json:"mcpServers"`
			}
			if err := json.Unmarshal(raw, &doc); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(doc.MCPServers, servers) {
				t.Fatalf("config = %#v, want %#v", doc.MCPServers, servers)
			}
			var top map[string]any
			if err := json.Unmarshal(raw, &top); err != nil {
				t.Fatal(err)
			}
			if len(top) != 1 || top["mcpServers"] == nil {
				t.Fatalf("top-level config = %#v", top)
			}
		})
	}
}

func TestMCPArgsAgyConfigFormat(t *testing.T) {
	dir := testMCPDir(t)
	env := []string{"HOME=/fake/home"}
	args, child, err := mcpArgs(dir, "agy", env, testMCPServers())
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 2 || args[0] != "--add-dir" || !filepath.IsAbs(args[1]) {
		t.Fatalf("args = %v", args)
	}
	if strings.Contains(strings.Join(args, " "), "secret-mcp-value") {
		t.Fatal("credential leaked into argv")
	}
	if !reflect.DeepEqual(child, env) {
		t.Fatalf("child env changed: %v", child)
	}
	root := args[1]
	if !strings.HasPrefix(root, dir+string(os.PathSeparator)) {
		t.Fatalf("agy dir %s not under session dir %s", root, dir)
	}
	checkMode(t, root, 0700)
	checkMode(t, filepath.Join(root, ".agents"), 0700)
	path := filepath.Join(root, ".agents", "mcp_config.json")
	checkMode(t, path, 0600)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	all, ok := top["mcpServers"].(map[string]any)
	if !ok || len(all) != 2 {
		t.Fatalf("mcpServers = %#v", top["mcpServers"])
	}
	local, ok := all["local_fs-1"].(map[string]any)
	if !ok {
		t.Fatalf("local server = %#v", all["local_fs-1"])
	}
	if local["command"] != "npx" || !reflect.DeepEqual(local["args"], []any{"-y", "server-fs"}) ||
		!reflect.DeepEqual(local["env"], map[string]any{"API_TOKEN": "secret-mcp-value"}) {
		t.Fatalf("local server = %#v", local)
	}
	if _, ok := local["serverUrl"]; ok {
		t.Fatalf("stdio server has serverUrl: %#v", local)
	}
	remote, ok := all["remote-http"].(map[string]any)
	if !ok {
		t.Fatalf("remote server = %#v", all["remote-http"])
	}
	if remote["serverUrl"] != "https://mcp.example.test/v1" {
		t.Fatalf("remote serverUrl = %#v", remote["serverUrl"])
	}
	if _, ok := remote["url"]; ok {
		t.Fatalf("remote server must use agy serverUrl format: %#v", remote)
	}
	if !reflect.DeepEqual(remote["headers"], map[string]any{"Authorization": "Bearer secret-mcp-value"}) {
		t.Fatalf("remote headers = %#v", remote["headers"])
	}
}

func TestMCPArgsCodexIsolatedHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	source := filepath.Join(home, ".codex")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	original := `model = "gpt-5"
approval_policy = "never"

[mcp_servers.keep]
command = "keep-command"
args = ["keep-arg"]
`
	sourceConfig := filepath.Join(source, "config.toml")
	if err := os.WriteFile(sourceConfig, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	sourceAuth := filepath.Join(source, "auth.json")
	if err := os.WriteFile(sourceAuth, []byte(`{"token":"virtual-test-auth"}`), 0600); err != nil {
		t.Fatal(err)
	}

	dir := testMCPDir(t)
	env := []string{"HOME=" + home, "PATH=/bin", "KEEP=yes"}
	args, child, err := mcpArgs(dir, "codex", env, testMCPServers())
	if err != nil {
		t.Fatal(err)
	}
	if len(args) != 0 {
		t.Fatalf("codex should not add flags: %v", args)
	}
	if strings.Contains(strings.Join(args, " "), "secret-mcp-value") {
		t.Fatal("credential leaked into argv")
	}
	codexHome, ok := envValue(child, "CODEX_HOME")
	if !ok || !filepath.IsAbs(codexHome) {
		t.Fatalf("CODEX_HOME = %q in %v", codexHome, child)
	}
	if !strings.HasPrefix(codexHome, filepath.Join(dir, ".alwayson")+string(os.PathSeparator)) {
		t.Fatalf("CODEX_HOME %s not under session .alwayson", codexHome)
	}
	checkMode(t, codexHome, 0700)
	checkMode(t, filepath.Join(codexHome, "config.toml"), 0600)
	if v, _ := envValue(child, "KEEP"); v != "yes" {
		t.Fatalf("other env not preserved: %v", child)
	}
	count := 0
	for _, kv := range child {
		if strings.HasPrefix(kv, "CODEX_HOME=") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("child env has %d CODEX_HOME entries: %v", count, child)
	}

	raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "auth.json") {
		t.Fatalf("unexpected auth content in config: %s", raw)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["model"] != "gpt-5" || cfg["approval_policy"] != "never" {
		t.Fatalf("unrelated fields not preserved: %#v", cfg)
	}
	servers, ok := cfg["mcp_servers"].(map[string]any)
	if !ok || len(servers) != 3 {
		t.Fatalf("mcp_servers = %#v", cfg["mcp_servers"])
	}
	keep, ok := servers["keep"].(map[string]any)
	if !ok || keep["command"] != "keep-command" {
		t.Fatalf("existing server not preserved: %#v", servers["keep"])
	}
	local, ok := servers["local_fs-1"].(map[string]any)
	if !ok {
		t.Fatalf("local server = %#v", servers["local_fs-1"])
	}
	if local["command"] != "npx" || !reflect.DeepEqual(local["args"], []any{"-y", "server-fs"}) ||
		!reflect.DeepEqual(local["env"], map[string]any{"API_TOKEN": "secret-mcp-value"}) {
		t.Fatalf("local server = %#v", local)
	}
	if _, ok := local["type"]; ok {
		t.Fatalf("codex server should not have type: %#v", local)
	}
	remote, ok := servers["remote-http"].(map[string]any)
	if !ok {
		t.Fatalf("remote server = %#v", servers["remote-http"])
	}
	if remote["url"] != "https://mcp.example.test/v1" {
		t.Fatalf("remote url = %#v", remote["url"])
	}
	if !reflect.DeepEqual(remote["http_headers"], map[string]any{"Authorization": "Bearer secret-mcp-value"}) {
		t.Fatalf("remote http_headers = %#v", remote["http_headers"])
	}
	if _, ok := remote["headers"]; ok {
		t.Fatalf("codex remote must use http_headers: %#v", remote)
	}

	authInfo, err := os.Lstat(filepath.Join(codexHome, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if authInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("auth.json is not a symlink: %v", authInfo.Mode())
	}
	target, err := os.Readlink(filepath.Join(codexHome, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if target != sourceAuth {
		t.Fatalf("auth symlink target = %q, want %q", target, sourceAuth)
	}
	if after, err := os.ReadFile(sourceConfig); err != nil || string(after) != original {
		t.Fatalf("source config modified: %v %q", err, after)
	}
}

func TestMCPArgsCodexPrefersEnvCodexHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	homeCodex := filepath.Join(home, ".codex")
	altCodex := filepath.Join(t.TempDir(), "alt-codex")
	for _, dir := range []string{homeCodex, altCodex} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(homeCodex, "config.toml"), []byte("model = \"from-home\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altCodex, "config.toml"), []byte("model = \"from-env\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	auth := filepath.Join(altCodex, "auth.json")
	if err := os.WriteFile(auth, []byte("virtual"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := testMCPDir(t)
	env := []string{"HOME=" + home, "CODEX_HOME=" + altCodex}
	servers := map[string]mcpServer{"s": {Type: "stdio", Command: "cmd"}}
	_, child, err := mcpArgs(dir, "codex", env, servers)
	if err != nil {
		t.Fatal(err)
	}
	codexHome, _ := envValue(child, "CODEX_HOME")
	raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg["model"] != "from-env" {
		t.Fatalf("did not read CODEX_HOME config: %#v", cfg)
	}
	target, err := os.Readlink(filepath.Join(codexHome, "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if target != auth {
		t.Fatalf("auth symlink = %q, want %q", target, auth)
	}
}

func TestMCPArgsCodexWithoutSourceConfig(t *testing.T) {
	dir := testMCPDir(t)
	env := []string{"PATH=/bin"}
	servers := map[string]mcpServer{"remote": {Type: "http", URL: "https://example.test/mcp"}}
	_, child, err := mcpArgs(dir, "codex", env, servers)
	if err != nil {
		t.Fatal(err)
	}
	codexHome, ok := envValue(child, "CODEX_HOME")
	if !ok {
		t.Fatal("missing CODEX_HOME")
	}
	raw, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	serversMap, ok := cfg["mcp_servers"].(map[string]any)
	if !ok || len(serversMap) != 1 {
		t.Fatalf("mcp_servers = %#v", cfg["mcp_servers"])
	}
	if _, err := os.Lstat(filepath.Join(codexHome, "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("unexpected auth.json: %v", err)
	}
}

func TestMCPArgsErrorsDoNotLeakCredentials(t *testing.T) {
	const secret = "very-secret-mcp-credential"
	servers := map[string]mcpServer{
		"bad": {
			Type:    "sse",
			Command: "cmd-" + secret,
			Env:     map[string]string{"TOKEN": secret},
			Headers: map[string]string{"Authorization": "Bearer " + secret},
		},
	}
	dir := testMCPDir(t)
	env := []string{"HOME=/fake", "SECRET=" + secret}
	args, child, err := mcpArgs(dir, "unknown", env, servers)
	if err == nil {
		t.Fatal("expected provider error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked credential: %v", err)
	}
	if len(args) != 0 || child != nil {
		t.Fatalf("unexpected result args=%v child=%v", args, child)
	}

	servers = map[string]mcpServer{
		"bad": {Type: "sse", URL: "https://example.test/?token=" + secret, Headers: map[string]string{"X": secret}},
	}
	for _, provider := range []string{"claude", "codebuddy", "qodercli", "agy", "codex"} {
		_, _, err := mcpArgs(testMCPDir(t), provider, env, servers)
		if err == nil {
			t.Fatalf("%s: expected type error", provider)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("%s leaked credential: %v", provider, err)
		}
	}

	home := filepath.Join(t.TempDir(), "home")
	source := filepath.Join(home, ".codex")
	if err := os.MkdirAll(source, 0700); err != nil {
		t.Fatal(err)
	}
	bad := "model = \"" + secret + "\"\nbroken = [\n"
	if err := os.WriteFile(filepath.Join(source, "config.toml"), []byte(bad), 0600); err != nil {
		t.Fatal(err)
	}
	valid := map[string]mcpServer{"s": {Type: "stdio", Command: "cmd", Env: map[string]string{"TOKEN": secret}}}
	_, _, err = mcpArgs(testMCPDir(t), "codex", []string{"HOME=" + home}, valid)
	if err == nil {
		t.Fatal("expected invalid config error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("parse error leaked credential: %v", err)
	}
}
