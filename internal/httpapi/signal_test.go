package httpapi

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"alwayson/internal/core"
)

func TestDecodeSignal(t *testing.T) {
	const data = `"type":"build.completed","source_event_id":"build-1024","payload":{"id":123456789123456789,"target":"untrusted","source":"other"}`
	const full = `{"source":"ci",` + data + `}`
	for _, tc := range []struct{ source, body string }{
		{"", full},
		{"ci", full},
		{"ci", `{` + data + `}`},
		{"ci", full + strings.Repeat(" ", maxSignalBody-len(full))},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.SetPathValue("source", tc.source)
		got, err := decodeSignal(r)
		if err != nil || got.Source != "ci" || got.Type != "build.completed" || got.Key != "build-1024" ||
			got.Payload["id"] != json.Number("123456789123456789") || got.Payload["target"] != "untrusted" ||
			got.Payload["source"] != "other" {
			t.Fatalf("decoded %+v, %v", got, err)
		}
	}
}

func TestDecodeSignalRejectsInvalidEnvelope(t *testing.T) {
	const fields = `"type":"build.completed","source_event_id":"build-1024","payload":{}`
	const full = `{"source":"ci",` + fields + `}`
	for _, tc := range []struct{ source, body string }{
		{"", `{` + fields + `}`},
		{"ci", `{"source":"other",` + fields + `}`},
		{"ci", `{"source":"",` + fields + `}`},
		{"ci", `{"source":null,` + fields + `}`},
		{"ci", `{"source":"other","source":"ci",` + fields + `}`},
		{"ci", `{"Source":"other",` + fields + `}`},
		{"ci", `{"action":"run",` + fields + `}`},
		{"ci", `{"target":{"kind":"chat"},` + fields + `}`},
		{"ci", `{"script_id":"run",` + fields + `}`},
		{"ci", `{"type":"ok","source_event_id":"k","payload":[]}`},
		{"ci", `{"type":"ok","source_event_id":"k","payload":null}`},
		{"ci", `{"type":"ok","source_event_id":"k"}`},
		{"ci", `{"type":"ok","payload":{}}`},
		{"ci", `{"source_event_id":"k","payload":{}}`},
		{"", full + "{}"}, {"", "null"}, {"", "["}, {"ci", "{"},
		{"ci", strings.Replace(full, "build", "\xff", 1)},
		{"", full + strings.Repeat(" ", maxSignalBody-len(full)+1)},
		{"ci", full + strings.Repeat(" ", maxSignalBody-len(full)+1)},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.ContentLength = -1
		r.SetPathValue("source", tc.source)
		if _, err := decodeSignal(r); !errors.Is(err, core.ErrInvalid) {
			t.Errorf("source %q body %.120q got %v", tc.source, tc.body, err)
		}
	}
}
