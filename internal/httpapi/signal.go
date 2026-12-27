package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"alwayson/internal/core"
)

const maxSignalBody = 64 << 10

func decodeSignal(r *http.Request) (core.SignalInput, error) {
	var in core.SignalInput
	body, err := io.ReadAll(io.LimitReader(r.Body, maxSignalBody+1))
	if err != nil || len(body) > maxSignalBody || !utf8.Valid(body) {
		return in, core.ErrInvalid
	}
	// Only accept the exact envelope keys once each. A second source
	// must not override a mismatching webhook source.
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return in, core.ErrInvalid
	}
	fields := map[string]any{
		"source": &in.Source, "type": &in.Type,
		"source_event_id": &in.Key, "payload": &in.Payload,
	}
	for d.More() {
		tok, err := d.Token()
		name, ok := tok.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return in, core.ErrInvalid
		}
		delete(fields, name)
	}
	if tok, err := d.Token(); err != nil || tok != json.Delim('}') || d.Decode(new(any)) != io.EOF {
		return in, core.ErrInvalid
	}
	if source := r.PathValue("source"); source != "" {
		_, omitted := fields["source"]
		if !omitted && in.Source != source {
			return in, core.ErrInvalid
		}
		in.Source = source
	}
	if strings.TrimSpace(in.Source) == "" || strings.TrimSpace(in.Type) == "" ||
		strings.TrimSpace(in.Key) == "" || in.Payload == nil {
		return in, core.ErrInvalid
	}
	return in, nil
}
