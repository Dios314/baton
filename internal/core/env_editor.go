package core

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"unicode/utf8"

	"alwayson/internal/logbook"
)

// ProjectEnvironment contains private declarations. Keep it separate from
// RuntimeView so no GET kind can select values.
type ProjectEnvironment struct {
	ProjectID   string            `json:"project_id"`
	Revision    int64             `json:"revision"`
	Active      string            `json:"active"`
	Items       map[string]string `json:"items"`
	ProfileKeys []string          `json:"profile_keys"`
}

// RevealEnvironment reads the revision and the stored project layer together.
// A launch plan would overlay the profile and might resolve host references.
func (s *Store) RevealEnvironment() (ProjectEnvironment, error) {
	var view ProjectEnvironment
	err := s.transaction(func(tx *sql.Tx) error {
		ctrl, err := control(tx)
		if err != nil {
			return err
		}
		cfg, err := loadRuntime(tx)
		if err != nil {
			return err
		}
		view = ProjectEnvironment{
			ProjectID: ctrl.ID, Revision: ctrl.Revision, Active: cfg.Active,
			Items: cfg.Env, ProfileKeys: envNames(cfg.Profiles[cfg.Active].Env),
		}
		return logbook.Append(tx, logbook.Entry{Kind: "runtime", Action: "env.reveal", Level: "info", Revision: ctrl.Revision})
	})
	if err != nil {
		return ProjectEnvironment{}, err
	}
	slog.Info("env.reveal", "project_id", view.ProjectID, "revision", view.Revision, "count", len(view.Items))
	return view, nil
}

// DecodeEnvironment checks the JSON shape for both the CLI and the API.
// Direct decoding to a map silently overwrites duplicates and accepts null.
func DecodeEnvironment(raw json.RawMessage) (map[string]string, error) {
	if !utf8.Valid(raw) {
		return nil, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, invalid("expected an environment object")
	}
	env := make(map[string]string)
	for d.More() {
		if len(env) >= maxVariables {
			return nil, invalid("too many variables")
		}
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil, ErrInvalid
		}
		if _, exists := env[key]; exists {
			return nil, invalid("duplicate environment key")
		}
		t, err = d.Token()
		value, ok := t.(string)
		if err != nil || !ok {
			return nil, invalid("expected a string environment value")
		}
		env[key] = value
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') {
		return nil, ErrInvalid
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, ErrInvalid
	}
	return env, nil
}

// IsEnvKey reports whether name has the syntax of an environment key.
// Reserved names are still assignments when detecting pasted text.
func IsEnvKey(name string) bool {
	return envKey.MatchString(name)
}

// IsReservedEnvKey distinguishes a protected name from an invalid value.
func IsReservedEnvKey(name string) bool {
	return reservedEnv(name)
}

// ValidateEnvVariables checks project declarations without resolving references.
func ValidateEnvVariables(vars map[string]string) error {
	return validateVariables(vars, false)
}
