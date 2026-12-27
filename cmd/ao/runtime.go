package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"alwayson/internal/core"
)

const skillLimit = 1 << 20

type runtimeFlags struct {
	name        string
	version     string
	revision    int64
	hasName     bool
	hasVersion  bool
	hasRevision bool
}

// runtimeArgs separates positional arguments from the small set of options
// supported by runtime commands. Options may appear before or after the
// positional arguments; a lone "-" stays positional for stdin JSON.
func runtimeArgs(args []string, allowName, allowVersion, allowRevision bool) ([]string, runtimeFlags, error) {
	var rf runtimeFlags
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		option := strings.TrimPrefix(a[1:], "-")
		key, val, hasValue := strings.Cut(option, "=")
		takeValue := func() (string, error) {
			if hasValue {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", errUsage
			}
			i++
			return args[i], nil
		}
		switch key {
		case "name":
			if !allowName || rf.hasName {
				return nil, rf, errUsage
			}
			v, err := takeValue()
			if err != nil || strings.TrimSpace(v) == "" {
				return nil, rf, errUsage
			}
			rf.name, rf.hasName = v, true
		case "version":
			if !allowVersion || rf.hasVersion {
				return nil, rf, errUsage
			}
			v, err := takeValue()
			if err != nil || strings.TrimSpace(v) == "" {
				return nil, rf, errUsage
			}
			rf.version, rf.hasVersion = v, true
		case "revision":
			if !allowRevision || rf.hasRevision {
				return nil, rf, errUsage
			}
			v, err := takeValue()
			if err != nil || strings.TrimSpace(v) == "" {
				return nil, rf, fmt.Errorf("--revision 需要正整数，%w", errUsage)
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 1 {
				return nil, rf, fmt.Errorf("--revision 需要正整数，%w", errUsage)
			}
			rf.revision, rf.hasRevision = n, true
		default:
			return nil, rf, errUsage
		}
	}
	return positional, rf, nil
}

func (rf runtimeFlags) apply(body object) {
	if rf.hasRevision {
		body["revision"] = rf.revision
	}
}

func (c *client) runtimeRequest(project string, body any) error {
	return c.send("POST", "/projects/"+project+"/runtime", body)
}

func (c *client) objectArg(arg string) (json.RawMessage, error) {
	b, err := c.jsonArg(arg)
	if err != nil {
		return nil, err
	}
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '{' {
		return nil, fmt.Errorf("需要 JSON 对象，%w", errUsage)
	}
	return json.RawMessage(b), nil
}

func (c *client) envValuesArg(arg string) (map[string]string, error) {
	raw, err := c.objectArg(arg)
	if err != nil {
		return nil, err
	}
	values, err := core.DecodeEnvironment(raw)
	if err != nil {
		return nil, fmt.Errorf("请提供无重复键的环境变量对象，值必须是字符串，%w", errUsage)
	}
	for key := range values {
		if !core.IsEnvKey(key) {
			return nil, fmt.Errorf("环境变量名无效，%w", errUsage)
		}
	}
	return values, nil
}

func (c *client) replaceEnv(project string, args []string) error {
	pos, rf, err := runtimeArgs(args, false, false, true)
	if err != nil {
		return err
	}
	if len(pos) != 1 || !rf.hasRevision {
		return fmt.Errorf("替换环境变量需要 JSON 对象或 - 和正整数 --revision，%w", errUsage)
	}
	values, err := c.envValuesArg(pos[0])
	if err != nil {
		return err
	}
	body := privateRequest{"op": "env.replace", "revision": rf.revision, "value": values}
	// 只输出写入回执，防止服务端附带的环境变量进入标准输出。
	var receipt struct {
		OK       bool  `json:"ok"`
		Revision int64 `json:"revision"`
	}
	if _, err := c.readJSON(context.Background(), "POST", "/projects/"+project+"/runtime", body, &receipt); err != nil {
		return err
	}
	if !receipt.OK || receipt.Revision < rf.revision {
		return errors.New("未收到有效的替换回执，请先核对项目版本")
	}
	if err := json.NewEncoder(c.out).Encode(receipt); err != nil {
		return errors.New("传输响应失败")
	}
	return nil
}

func (c *client) runtimeCommand(project, cmd string, args []string) (bool, error) {
	switch cmd {
	case "env list", "skill list", "mcp list", "profile list":
		if len(args) != 0 {
			return true, errUsage
		}
		kind := strings.TrimSuffix(cmd, " list")
		return true, c.send("GET", "/projects/"+project+"/runtime/"+kind, nil)

	case "profile inspect":
		pos, _, err := runtimeArgs(args, false, false, false)
		if err != nil || len(pos) > 1 {
			return true, errUsage
		}
		path := "/projects/" + project + "/runtime/inspect"
		if len(pos) == 1 {
			if !idPattern.MatchString(pos[0]) {
				return true, errUsage
			}
			path += "?profile=" + pos[0]
		}
		return true, c.send("GET", path, nil)

	case "env reveal":
		f := flags()
		showValues := f.Bool("show-values", false, "")
		if parse(f, args) != nil || !*showValues {
			return true, fmt.Errorf("查看项目环境变量值需显式传入 --show-values，%w", errUsage)
		}
		return true, c.send("POST", "/projects/"+project+"/runtime/env/reveal", privateRequest{})

	case "env replace":
		return true, c.replaceEnv(project, args)

	case "env set":
		pos, rf, err := runtimeArgs(args, false, false, true)
		if err != nil || len(pos) != 2 || !core.IsEnvKey(pos[0]) {
			return true, usageErr(err)
		}
		body := object{"op": "env.set", "name": pos[0], "value": pos[1]}
		rf.apply(body)
		return true, c.runtimeRequest(project, privateRequest(body))

	case "env unset":
		pos, rf, err := runtimeArgs(args, false, false, true)
		if err != nil || len(pos) != 1 || !core.IsEnvKey(pos[0]) {
			return true, usageErr(err)
		}
		body := object{"op": "env.unset", "name": pos[0]}
		rf.apply(body)
		return true, c.runtimeRequest(project, privateRequest(body))

	case "skill remove", "mcp remove", "profile use", "profile remove":
		pos, rf, err := runtimeArgs(args, false, false, true)
		if err != nil || len(pos) != 1 || !idPattern.MatchString(pos[0]) {
			return true, usageErr(err)
		}
		op := map[string]string{
			"skill remove": "skill.remove", "mcp remove": "mcp.remove",
			"profile use": "profile.use", "profile remove": "profile.remove",
		}[cmd]
		body := object{"op": op, "name": pos[0]}
		rf.apply(body)
		return true, c.runtimeRequest(project, body)

	case "profile clear":
		pos, rf, err := runtimeArgs(args, false, false, true)
		if err != nil || len(pos) != 0 {
			return true, usageErr(err)
		}
		body := object{"op": "profile.clear"}
		rf.apply(body)
		return true, c.runtimeRequest(project, body)

	case "skill install":
		pos, rf, err := runtimeArgs(args, true, true, true)
		if err != nil || len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
			return true, usageErr(err)
		}
		name := rf.name
		if !rf.hasName {
			name = filepath.Base(filepath.Clean(pos[0]))
		}
		if !idPattern.MatchString(name) {
			return true, fmt.Errorf("技能名称无效，%w", errUsage)
		}
		files, err := readSkillDir(pos[0])
		if err != nil {
			return true, err
		}
		body := object{
			"op": "skill.install", "name": name,
			"value": object{"version": rf.version, "files": files},
		}
		rf.apply(body)
		return true, c.runtimeRequest(project, body)

	case "mcp add", "profile put":
		pos, rf, err := runtimeArgs(args, false, false, true)
		if err != nil || len(pos) != 2 || !idPattern.MatchString(pos[0]) {
			return true, usageErr(err)
		}
		value, err := c.objectArg(pos[1])
		if err != nil {
			return true, err
		}
		op := "mcp.add"
		if cmd == "profile put" {
			op = "profile.put"
		}
		body := object{"op": op, "name": pos[0], "value": value}
		rf.apply(body)
		return true, c.runtimeRequest(project, body)

	case "skill bind", "skill unbind", "mcp bind", "mcp unbind":
		pos, rf, err := runtimeArgs(args, false, false, true)
		if err != nil || len(pos) != 2 || !idPattern.MatchString(pos[0]) || !idPattern.MatchString(pos[1]) {
			return true, usageErr(err)
		}
		op := strings.Replace(cmd, " ", ".", 1)
		body := object{"op": op, "name": pos[1], "profile": pos[0]}
		rf.apply(body)
		return true, c.runtimeRequest(project, body)
	}
	return false, nil
}

func usageErr(err error) error {
	if err == nil || errors.Is(err, errUsage) {
		return errUsage
	}
	return err
}

func readSkillDir(dir string) (map[string]string, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, errors.New("无法读取技能目录")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("技能目录不能是符号链接，%w", errUsage)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("技能路径必须是目录，%w", errUsage)
	}
	files := make(map[string]string)
	total := 0
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return errors.New("无法读取技能目录")
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("技能文件越出目录，%w", errUsage)
		}
		if !utf8.ValidString(rel) {
			return fmt.Errorf("技能路径不是有效 UTF-8，%w", errUsage)
		}
		mode := d.Type()
		if mode&os.ModeSymlink != 0 {
			return fmt.Errorf("技能目录不能含符号链接，%w", errUsage)
		}
		if d.IsDir() {
			return nil
		}
		if !mode.IsRegular() {
			return fmt.Errorf("技能目录只能含普通文件，%w", errUsage)
		}
		fileInfo, err := d.Info()
		if err != nil {
			return errors.New("无法读取技能文件")
		}
		if !fileInfo.Mode().IsRegular() {
			return fmt.Errorf("技能目录只能含普通文件，%w", errUsage)
		}
		if fileInfo.Size() > int64(skillLimit-total) {
			return fmt.Errorf("技能内容超过 1 MiB，%w", errUsage)
		}
		f, err := os.Open(path)
		if err != nil {
			return errors.New("无法读取技能文件")
		}
		remaining := int64(skillLimit - total)
		b, readErr := io.ReadAll(io.LimitReader(f, remaining+1))
		closeErr := f.Close()
		if readErr != nil || closeErr != nil {
			return errors.New("无法读取技能文件")
		}
		if int64(len(b)) > remaining {
			return fmt.Errorf("技能内容超过 1 MiB，%w", errUsage)
		}
		if !utf8.Valid(b) {
			return fmt.Errorf("技能文件必须是有效 UTF-8，%w", errUsage)
		}
		if len(files) >= 256 || bytes.IndexByte(b, 0) >= 0 {
			return fmt.Errorf("技能包限 256 个 UTF-8 文本文件，%w", errUsage)
		}
		total += len(b)
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, ok := files["SKILL.md"]; !ok {
		return nil, fmt.Errorf("技能目录缺少 SKILL.md，%w", errUsage)
	}
	return files, nil
}
