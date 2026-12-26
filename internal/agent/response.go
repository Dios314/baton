package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
)

type response struct {
	text, session, model string
	tokens               int
	reported             bool
}
type usage struct {
	Input  *int `json:"input_tokens"`
	Output *int `json:"output_tokens"`
	Total  *int `json:"total_tokens"`
}

func (r *response) observe(u usage, session, model string) {
	if session != "" {
		r.session = session
	}
	if model != "" {
		r.model = model
	}
	if u.Total != nil && *u.Total > 0 {
		r.tokens, r.reported = *u.Total, true
		return
	}
	n := 0
	for _, count := range []*int{u.Input, u.Output} {
		if count != nil {
			if *count < 0 || *count > math.MaxInt-n {
				return
			}
			n += *count
		}
	}
	if u.Input != nil || u.Output != nil || u.Total != nil && *u.Total == 0 {
		r.tokens, r.reported = n, true
	}
}

// Some providers return JSONL, others one JSON object, and CodeBuddy may
// return an array containing tool/assistant messages before its final result.
func parseResponse(name string, data []byte) (response, error) {
	var out response
	var complete bool
	parse := func(raw json.RawMessage) error {
		var head struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(raw, &head); err != nil {
			return errors.New("invalid CLI event")
		}
		switch name {
		case "codex":
			var e struct {
				Thread string `json:"thread_id"`
				Model  string
				Item   struct{ Type, Text, Phase string }
				Usage  usage
			}
			if err := json.Unmarshal(raw, &e); err != nil {
				return errors.New("invalid codex event")
			}
			switch head.Type {
			case "thread.started":
				out.observe(e.Usage, e.Thread, e.Model)
			case "item.completed":
				if e.Item.Type == "agent_message" && e.Item.Phase != "commentary" {
					out.text = e.Item.Text
				}
			case "turn.failed", "error":
				out.observe(e.Usage, e.Thread, e.Model)
				return errors.New(diagnostic(string(raw)))
			case "turn.completed":
				complete = true
				out.observe(e.Usage, e.Thread, e.Model)
			}
		case "agy":
			var r struct {
				Conversation  string `json:"conversation_id"`
				Status, Model string
				Response      json.RawMessage
				Usage         usage
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return errors.New("invalid agy result")
			}
			out.observe(r.Usage, r.Conversation, r.Model)
			switch strings.ToUpper(r.Status) {
			case "SUCCESS", "COMPLETED":
			default:
				return errors.New(diagnostic(string(raw)))
			}
			if err := out.readText(r.Response); err != nil {
				return err
			}
			complete = true
		default:
			if head.Type != "result" && head.Type != "error" && head.Type != "system" {
				return nil
			}
			var r struct {
				Session        string `json:"session_id"`
				Failed         bool   `json:"is_error"`
				Stop           string `json:"stop_reason"`
				Subtype, Model string
				Result         json.RawMessage
				Usage          usage
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return errors.New("invalid CLI result")
			}
			if head.Type == "system" {
				if r.Subtype == "init" {
					out.observe(usage{}, r.Session, r.Model)
				}
				return nil
			}
			out.observe(r.Usage, r.Session, r.Model)
			if head.Type == "error" || r.Failed || r.Subtype != "success" || r.Stop == "max_tokens" || r.Stop == "refusal" {
				return errors.New(diagnostic(string(raw)))
			}
			if err := out.readText(r.Result); err != nil {
				return err
			}
			complete = true
		}
		return nil
	}
	// Decode arrays one event at a time so a truncated final item cannot
	// discard a complete init/usage event. Later receipts cannot turn an
	// earlier provider failure into a successful run.
	data = bytes.TrimSpace(data)
	dec := json.NewDecoder(bytes.NewReader(data))
	array := len(data) > 0 && data[0] == '['
	if array {
		if _, err := dec.Token(); err != nil {
			return out, errors.New("malformed CLI output")
		}
	}
	var failure error
	for !array || dec.More() {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if !array && err == io.EOF {
			break
		}
		if err != nil {
			return out, errors.New("malformed CLI output")
		}
		if err = parse(raw); err != nil && failure == nil {
			failure = err
		}
	}
	if array {
		if end, err := dec.Token(); err != nil || end != json.Delim(']') || dec.Decode(new(json.RawMessage)) != io.EOF {
			return out, errors.New("malformed CLI output")
		}
	}
	if failure != nil {
		return out, failure
	}
	if !complete {
		return out, errors.New("missing final success event")
	}
	out.text = strings.TrimSpace(out.text)
	return out, nil
}

// Errors may contain an object instead of a string. Parse the payload only
// after collecting the receipt and checking the provider's terminal status.
func (r *response) readText(data json.RawMessage) error {
	r.text = ""
	if len(data) > 0 && json.Unmarshal(data, &r.text) != nil {
		return errors.New("invalid CLI result text")
	}
	return nil
}
