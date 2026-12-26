package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type response struct {
	text, session string
	tokens        int
}
type usage struct {
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
	Total  int `json:"total_tokens"`
}

func (u usage) tokens() int {
	if u.Total > 0 {
		return u.Total
	}
	return u.Input + u.Output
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
				Item   struct{ Type, Text, Phase string }
				Usage  usage
			}
			if err := json.Unmarshal(raw, &e); err != nil {
				return errors.New("invalid codex event")
			}
			switch head.Type {
			case "thread.started":
				out.session = e.Thread
			case "item.completed":
				if e.Item.Type == "agent_message" && e.Item.Phase != "commentary" {
					out.text = e.Item.Text
				}
			case "turn.failed", "error":
				return errors.New(diagnostic(string(raw)))
			case "turn.completed":
				complete = true
				out.tokens = e.Usage.tokens()
			}
		case "agy":
			var r struct {
				Conversation     string `json:"conversation_id"`
				Status, Response string
				Usage            usage
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return errors.New("invalid agy result")
			}
			switch strings.ToUpper(r.Status) {
			case "SUCCESS", "COMPLETED":
			default:
				return errors.New(diagnostic(string(raw)))
			}
			complete = true
			out = response{r.Response, r.Conversation, r.Usage.tokens()}
		default:
			if head.Type == "error" {
				return errors.New(diagnostic(string(raw)))
			}
			if head.Type != "result" {
				return nil
			}
			var r struct {
				Session         string `json:"session_id"`
				Failed          bool   `json:"is_error"`
				Stop            string `json:"stop_reason"`
				Subtype, Result string
				Usage           usage
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return errors.New("invalid CLI result")
			}
			if r.Failed || r.Subtype != "success" || r.Stop == "max_tokens" || r.Stop == "refusal" {
				return errors.New(diagnostic(string(raw)))
			}
			out = response{r.Result, r.Session, r.Usage.tokens()}
			complete = true
		}
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return out, errors.New("malformed CLI output")
		}
		if raw[0] == '[' {
			var list []json.RawMessage
			if err = json.Unmarshal(raw, &list); err != nil {
				return out, err
			}
			for _, item := range list {
				if err = parse(item); err != nil {
					return out, err
				}
			}
		} else if err = parse(raw); err != nil {
			return out, err
		}
	}
	if !complete {
		return out, fmt.Errorf("missing final success event")
	}
	out.text = strings.TrimSpace(out.text)
	return out, nil
}
