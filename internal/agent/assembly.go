package agent

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"alwayson/internal/core"
	"alwayson/skills"
)

type launch struct {
	env           []string
	flags         []string
	model, effort string
}

func (h *Host) assemble(dir string, in *core.Turn, prompt string) (launch, error) {
	name := in.Agent
	plan := in.Plan
	if plan == nil {
		plan = &core.SessionPlan{}
		for _, a := range h.Agents() {
			if a.Name == name {
				plan.Agent = a
				break
			}
		}
	}
	vars, servers, missing := plan.Resolve()
	if len(missing) > 0 {
		return launch{}, core.MissingDependencies(missing)
	}
	env := childEnv(dir)
	for _, k := range slices.Sorted(maps.Keys(vars)) {
		env = withEnv(env, k, vars[k])
	}
	if plan.Profile != "" {
		env = sessionVars(env, "PROFILE="+plan.Profile)
	}
	if h.api != "" && h.client != "" {
		var err error
		env, err = h.sessionEnv(env, dir, *in)
		if err != nil {
			return launch{}, err
		}
	} else if in.Workspace != "" {
		env = materialEnv(env, dir)
	}
	bundles := map[string]map[string]string{"baton": {"SKILL.md": skills.AlwaysOn}}
	for k, v := range plan.Skills {
		bundles[k] = v.Files
	}
	var brief strings.Builder
	brief.WriteString(prompt)
	native := nativeProfiles[name]
	cwd := dir
	if in.Workspace != "" {
		cwd = in.Workspace
	}
	env = withEnv(env, "PWD", cwd)
	env = sessionVars(env, "WORKSPACE="+cwd, "NATIVE_INSTRUCTION_PATH="+filepath.Join(dir, native.instruction))
	for _, k := range slices.Sorted(maps.Keys(plan.Skills)) {
		fmt.Fprintf(&brief, "\n项目技能 %s，按需读取 %s/%s/SKILL.md。", k, native.skills, k)
	}
	for _, k := range slices.Sorted(maps.Keys(servers)) {
		fmt.Fprintf(&brief, "\n已配置 MCP 服务 %s。", k)
	}
	for _, path := range plan.Instructions {
		if !core.ValidPath(path) {
			return launch{}, core.ErrInvalid
		}
		if path == "AGENTS.md" && native.instruction == "AGENTS.md" {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, path))
		if err != nil {
			return launch{}, core.MissingDependencies([]string{"file." + path})
		}
		// Keep large documents discoverable without duplicating them in rules.
		if brief.Len()+len(content) > 20000 {
			fmt.Fprintf(&brief, "\n请读取项目指令文件 %s。", path)
		} else {
			fmt.Fprintf(&brief, "\n\n## %s\n%s", path, content)
		}
	}
	location, err := installNative(dir, name, brief.String(), bundles)
	if err != nil {
		return launch{}, err
	}
	env = sessionVars(env, "NATIVE_SKILL_PATH="+location)
	if native.instruction == "AGENTS.md" {
		// The original is protected. Compare against the post-injection bytes
		// during collection so the appended runtime brief never enters the project.
		data, err := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
		if err != nil {
			return launch{}, err
		}
		in.Files = slices.Clone(in.Files)
		for i, d := range in.Files {
			if d.Path == "AGENTS.md" {
				in.Files[i].SHA = hash(string(data))
				in.Files[i].Bytes = len(data)
			}
		}
	}
	flags, env, err := mcpArgs(dir, name, env, servers)
	if err != nil {
		return launch{}, fmt.Errorf("%w: %s MCP configuration failed", core.ErrUnavailable, name)
	}
	return launch{env: env, flags: flags, model: plan.Agent.Model, effort: plan.Agent.Effort}, nil
}
