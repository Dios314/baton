package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"alwayson/internal/core"

	"github.com/BurntSushi/toml"
)

type mcpServer = core.MCPServer

// mcpArgs writes the provider-specific MCP configuration inside the session's
// private directory and returns any extra CLI flags plus the child environment.
func mcpArgs(dir, provider string, env []string, servers map[string]mcpServer) (args []string, child []string, err error) {
	if len(servers) == 0 {
		return nil, env, nil
	}
	for name, server := range servers {
		if server.Type != "http" && server.Type != "stdio" {
			return nil, nil, fmt.Errorf("unsupported MCP server type for %q", name)
		}
	}
	switch provider {
	case "claude", "codebuddy", "qodercli":
		path := filepath.Join(dir, ".alwayson", "mcp.json")
		if err = writeMCPJSON(path, map[string]any{"mcpServers": servers}); err != nil {
			return nil, nil, err
		}
		return []string{"--mcp-config", path}, env, nil
	case "agy":
		root, err := filepath.Abs(filepath.Join(dir, ".alwayson", "agy"))
		if err != nil {
			return nil, nil, errors.New("prepare agy MCP directory")
		}
		agentsDir := filepath.Join(root, ".agents")
		if err = ensurePrivateDir(filepath.Join(dir, ".alwayson")); err != nil {
			return nil, nil, errors.New("prepare MCP directory")
		}
		if err = ensurePrivateDir(root); err != nil {
			return nil, nil, errors.New("prepare agy MCP directory")
		}
		if err = ensurePrivateDir(agentsDir); err != nil {
			return nil, nil, errors.New("prepare agy MCP directory")
		}
		configured := make(map[string]any, len(servers))
		for name, server := range servers {
			entry := map[string]any{}
			if server.Type == "http" {
				// Antigravity reads remote endpoints from serverUrl.
				entry["serverUrl"] = server.URL
				if len(server.Headers) > 0 {
					entry["headers"] = server.Headers
				}
			} else {
				entry["command"] = server.Command
				if len(server.Args) > 0 {
					entry["args"] = server.Args
				}
				if len(server.Env) > 0 {
					entry["env"] = server.Env
				}
			}
			configured[name] = entry
		}
		if err = writeMCPJSON(filepath.Join(agentsDir, "mcp_config.json"), map[string]any{"mcpServers": configured}); err != nil {
			return nil, nil, err
		}
		return []string{"--add-dir", root}, env, nil
	case "codex":
		return codexMCPArgs(dir, env, servers)
	default:
		return nil, nil, fmt.Errorf("unsupported provider %q", provider)
	}
}

func codexMCPArgs(dir string, env []string, servers map[string]mcpServer) ([]string, []string, error) {
	alwaysOn := filepath.Join(dir, ".alwayson")
	codexHome := filepath.Join(alwaysOn, "codex")
	if err := ensurePrivateDir(alwaysOn); err != nil {
		return nil, nil, errors.New("prepare MCP directory")
	}
	if err := ensurePrivateDir(codexHome); err != nil {
		return nil, nil, errors.New("prepare codex directory")
	}

	source := ""
	if v, ok := envValue(env, "CODEX_HOME"); ok && v != "" {
		source = v
	} else if home, ok := envValue(env, "HOME"); ok && home != "" {
		source = filepath.Join(home, ".codex")
	}
	if source != "" {
		if abs, err := filepath.Abs(source); err == nil {
			source = abs
		}
	}

	cfg := map[string]any{}
	if source != "" {
		raw, err := os.ReadFile(filepath.Join(source, "config.toml"))
		if err == nil {
			if err := toml.Unmarshal(raw, &cfg); err != nil {
				return nil, nil, errors.New("invalid codex config.toml")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, errors.New("read codex config.toml")
		}
	}

	existing := map[string]any{}
	if old, ok := cfg["mcp_servers"].(map[string]any); ok {
		for name, entry := range old {
			existing[name] = entry
		}
	}
	for name, server := range servers {
		entry := map[string]any{}
		if server.Type == "http" {
			entry["url"] = server.URL
			if len(server.Headers) > 0 {
				entry["http_headers"] = server.Headers
			}
		} else {
			entry["command"] = server.Command
			if len(server.Args) > 0 {
				entry["args"] = server.Args
			}
			if len(server.Env) > 0 {
				entry["env"] = server.Env
			}
		}
		existing[name] = entry
	}
	cfg["mcp_servers"] = existing

	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return nil, nil, errors.New("encode codex config.toml")
	}
	if err := writePrivateFile(filepath.Join(codexHome, "config.toml"), buf.Bytes()); err != nil {
		return nil, nil, errors.New("write codex config.toml")
	}

	if source != "" {
		auth := filepath.Join(source, "auth.json")
		if _, err := os.Lstat(auth); err == nil {
			if err := os.Symlink(auth, filepath.Join(codexHome, "auth.json")); err != nil {
				return nil, nil, errors.New("link codex auth.json")
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, errors.New("inspect codex auth.json")
		}
	}

	return nil, withEnv(env, "CODEX_HOME", codexHome), nil
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return os.Chmod(path, 0700)
}

func writePrivateFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0600); err != nil {
		return err
	}
	return os.Chmod(path, 0600)
}

func writeMCPJSON(path string, value any) error {
	if err := ensurePrivateDir(filepath.Dir(path)); err != nil {
		return errors.New("prepare MCP config directory")
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return errors.New("encode MCP config")
	}
	data = append(data, '\n')
	if err := writePrivateFile(path, data); err != nil {
		return errors.New("write MCP config")
	}
	return nil
}

func envValue(env []string, key string) (string, bool) {
	prefix := key + "="
	value, found := "", false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			value, found = strings.TrimPrefix(kv, prefix), true
		}
	}
	return value, found
}

func withEnv(env []string, key, value string) []string {
	prefix := key + "="
	child := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			child = append(child, kv)
		}
	}
	return append(child, prefix+value)
}
