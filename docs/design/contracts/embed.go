// Package contracts exposes the original V1 tool definition to model adapters.
package contracts

import (
	_ "embed"
	"encoding/json"
)

//go:embed ask-user.schema.json
var schema []byte

func AskUser() json.RawMessage {
	var spec struct {
		Properties struct {
			Input json.RawMessage `json:"input"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema, &spec); err != nil {
		panic(err)
	}
	return spec.Properties.Input
}
