package httpapi

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"

	"alwayson/internal/core"
)

// The editor is a local terminal feature. The service's cross-origin guard
// also allows same-origin browsers, which have no reason to use the editor.
func checkEnvironmentEditor(r *http.Request) error {
	if !LocalRequest(r) {
		return core.ErrMissing
	}
	for name := range r.Header {
		name = http.CanonicalHeaderKey(name)
		if name == "Origin" || name == "Referer" || strings.HasPrefix(name, "Sec-Fetch-") {
			return core.ErrMissing
		}
	}
	kind, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
		return core.ErrInvalid
	}
	return nil
}

func revealEnvironment(r *http.Request, p *core.Store) (any, error) {
	if err := checkEnvironmentEditor(r); err != nil {
		return nil, err
	}
	// Require an explicit {}. Do not echo any rejected fields.
	if body, err := decode[*struct{}](r); err != nil || body == nil {
		return nil, core.ErrInvalid
	}
	return p.RevealEnvironment()
}

// Decode each envelope field once. In particular a second value or revision
// must not override the object or version the user intended to replace.
func decodeRuntimeChange(r *http.Request) (core.RuntimeChange, error) {
	var in core.RuntimeChange
	d := json.NewDecoder(r.Body)
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return in, core.ErrInvalid
	}
	fields := map[string]any{
		"op": &in.Op, "revision": &in.Revision, "value": &in.Value,
		"name": &in.Name, "profile": &in.Profile,
	}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		key = strings.ToLower(key)
		if err != nil || !ok || fields[key] == nil || d.Decode(fields[key]) != nil {
			return in, core.ErrInvalid
		}
		if key == "revision" && in.Revision == nil {
			return in, core.ErrInvalid
		}
		delete(fields, key)
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return in, core.ErrInvalid
	}
	if in.Op == "env.replace" && (fields["name"] == nil || fields["profile"] == nil) {
		return in, core.ErrInvalid
	}
	return in, nil
}
