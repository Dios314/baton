package main

import (
	"fmt"
	"strconv"
	"strings"
)

// execution is the optional per-scope runtime selection carried by chat,
// dispatch and work tuning requests. Empty fields are omitted from JSON.
type execution struct {
	Profile  string `json:"profile,omitempty"`
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	Effort   string `json:"effort,omitempty"`
}

func (e execution) empty() bool {
	return e.Profile == "" && e.Provider == "" && e.Model == "" && e.Effort == ""
}

func (e execution) put(body object) {
	if !e.empty() {
		body["execution"] = e
	}
}

func validToken(v string) bool {
	return v != "" && strings.TrimSpace(v) == v && !strings.HasPrefix(v, "-") && idPattern.MatchString(v)
}

func validModel(v string) bool {
	return v != "" && strings.TrimSpace(v) == v && len(v) <= 200 && !strings.HasPrefix(v, "-") && !strings.ContainsAny(v, "\x00\r\n")
}

func validEffort(v string) bool {
	return validToken(v) && len(v) <= 32
}

func validateExecution(profile, provider, model, effort string) error {
	if profile != "" && !validToken(profile) {
		return fmt.Errorf("--profile 无效，%w", errUsage)
	}
	if provider != "" && provider != "default" && !validToken(provider) {
		return fmt.Errorf("--agent 无效，%w", errUsage)
	}
	if model != "" && !validModel(model) {
		return fmt.Errorf("--model 无效，%w", errUsage)
	}
	if effort != "" && !validEffort(effort) {
		return fmt.Errorf("--effort 无效，%w", errUsage)
	}
	return nil
}

// workTune atomically changes the execution selection of a work item using
// optimistic concurrency. --inherit sends an explicit empty selection.
func (c *client) workTune(p, workID string, args []string) error {
	f := flags()
	version := f.Int64("config-version", 0, "")
	profile := f.String("profile", "", "")
	agent := f.String("agent", "", "")
	model := f.String("model", "", "")
	effort := f.String("effort", "", "")
	inherit := f.Bool("inherit", false, "")
	if err := parse(f, args); err != nil {
		return err
	}
	if !specified(f, "config-version") || *version < 0 {
		return fmt.Errorf("--config-version 需要非负整数，%w", errUsage)
	}
	if err := validateExecution(*profile, *agent, *model, *effort); err != nil {
		return err
	}
	selected := specified(f, "profile") || specified(f, "agent") || specified(f, "model") || specified(f, "effort")
	if *inherit && selected {
		return fmt.Errorf("--inherit 不能与 --profile、--agent、--model 或 --effort 同时使用，%w", errUsage)
	}
	if !*inherit && !selected {
		return fmt.Errorf("work tune 需要 --profile、--agent、--model、--effort 之一或 --inherit，%w", errUsage)
	}
	var exec execution
	if !*inherit {
		exec = execution{Profile: *profile, Provider: *agent, Model: *model, Effort: *effort}
		if exec.Provider == "default" {
			exec.Provider = ""
		}
	}
	body := object{"config_version": *version, "execution": exec}
	return c.send("PUT", p+"/work/"+workID+"/execution", body)
}

// profileTune atomically adjusts and enables a project profile. Options may
// appear before or after the positional profile name.
func (c *client) profileTune(project string, args []string) error {
	var name, provider, model, effort string
	var revision int64
	var haveName, haveRevision, haveProvider bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			for _, pos := range args[i+1:] {
				if haveName || pos == "" || strings.TrimSpace(pos) != pos {
					return errUsage
				}
				name, haveName = pos, true
			}
			break
		}
		if arg == "-" || !strings.HasPrefix(arg, "-") {
			if haveName || arg == "" || strings.TrimSpace(arg) != arg {
				return errUsage
			}
			name, haveName = arg, true
			continue
		}
		key := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		val, hasValue := key, false
		if k, v, ok := strings.Cut(key, "="); ok {
			key, val, hasValue = k, v, true
		}
		if key == "" {
			return errUsage
		}
		take := func() (string, bool) {
			if hasValue {
				return val, true
			}
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		switch key {
		case "revision":
			v, ok := take()
			if !ok || strings.TrimSpace(v) == "" {
				return fmt.Errorf("--revision 需要正整数，%w", errUsage)
			}
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n < 1 {
				return fmt.Errorf("--revision 需要正整数，%w", errUsage)
			}
			revision, haveRevision = n, true
		case "agent":
			v, ok := take()
			if !ok || strings.TrimSpace(v) == "" {
				return fmt.Errorf("--agent 不能为空，%w", errUsage)
			}
			provider, haveProvider = v, true
		case "model":
			v, ok := take()
			if !ok || strings.TrimSpace(v) == "" {
				return fmt.Errorf("--model 不能为空，%w", errUsage)
			}
			model = v
		case "effort":
			v, ok := take()
			if !ok || strings.TrimSpace(v) == "" {
				return fmt.Errorf("--effort 不能为空，%w", errUsage)
			}
			effort = v
		default:
			return errUsage
		}
	}
	if !haveName || !haveRevision || !haveProvider || !validToken(name) {
		return errUsage
	}
	if err := validateExecution("", provider, model, effort); err != nil {
		return err
	}
	value := execution{Provider: provider, Model: model, Effort: effort}
	body := object{"op": "profile.tune", "name": name, "revision": revision, "value": value}
	return c.send("POST", "/projects/"+project+"/runtime", body)
}
