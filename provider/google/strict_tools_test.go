// Copyright (c) 2026 Matthew Winter
//
// This source code is licensed under the MIT license found in the LICENSE file
// in the root directory of this source tree.

package google

import (
	"fmt"
	"testing"

	"github.com/wintermi/sigma"
)

// Strict tool metadata used to be ignored on Gemini, so a strict tool got its
// original schema and AUTO mode, and calls were never validated.
func TestGenerativePayloadStrictTools(t *testing.T) {
	t.Parallel()

	schema := sigma.Schema{
		"type":       "object",
		"properties": map[string]any{"city": map[string]any{"type": "string"}, "units": map[string]any{"type": "string"}},
		"required":   []any{"city"},
	}
	strictTool := sigma.Tool{Name: "weather", InputSchema: schema, ProviderMetadata: map[string]any{"strict": true}}
	plainTool := sigma.Tool{Name: "weather", InputSchema: schema}

	tests := []struct {
		name       string
		model      sigma.Model
		tool       sigma.Tool
		opts       sigma.Options
		wantStrict bool
		wantMode   string
	}{
		{name: "gemini 3", model: sigma.Model{ID: "gemini-3-pro-preview"}, tool: strictTool, wantStrict: true, wantMode: "VALIDATED"},
		{name: "auto choice", model: sigma.Model{ID: "gemini-3-pro-preview"}, tool: strictTool, opts: sigma.Options{ToolChoice: "auto"}, wantStrict: true, wantMode: "VALIDATED"},
		{name: "any choice", model: sigma.Model{ID: "gemini-3-pro-preview"}, tool: strictTool, opts: sigma.Options{ToolChoice: "any"}, wantStrict: true, wantMode: "ANY"},
		{name: "none choice", model: sigma.Model{ID: "gemini-3-pro-preview"}, tool: strictTool, opts: sigma.Options{ToolChoice: "none"}, wantStrict: true, wantMode: "NONE"},
		{
			name:  "explicit tool config",
			model: sigma.Model{ID: "gemini-3-pro-preview"},
			tool:  strictTool,
			opts: sigma.Options{ProviderOptions: map[sigma.ProviderID]map[string]any{
				sigma.ProviderGoogle: {"function_calling_config": map[string]any{"mode": "AUTO"}},
			}},
			wantStrict: true,
			wantMode:   "AUTO",
		},
		{name: "not strict", model: sigma.Model{ID: "gemini-3-pro-preview"}, tool: plainTool},
		{name: "gemini 2.5", model: sigma.Model{ID: "gemini-2.5-pro"}, tool: strictTool},
		{name: "override on", model: sigma.Model{ID: "house-model", ProviderMetadata: map[string]any{"supportsStrictTools": true}}, tool: strictTool, wantStrict: true, wantMode: "VALIDATED"},
		{name: "override off", model: sigma.Model{ID: "gemini-3-pro-preview", ProviderMetadata: map[string]any{"supportsStrictTools": false}}, tool: strictTool},
		{
			name:  "openapi parameters format",
			model: sigma.Model{ID: "gemini-3-pro-preview"},
			tool:  strictTool,
			opts: sigma.Options{ProviderOptions: map[sigma.ProviderID]map[string]any{
				sigma.ProviderGoogle: {"tool_schema_format": "parameters"},
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			model := tt.model
			model.Provider = sigma.ProviderGoogle
			payload, err := generativePayload(model, sigma.Request{
				Messages: []sigma.Message{sigma.UserText("weather?")},
				Tools:    []sigma.Tool{tt.tool},
			}, tt.opts)
			if err != nil {
				t.Fatalf("generativePayload returned error: %v", err)
			}
			declaration := payload["tools"].([]map[string]any)[0]["functionDeclarations"].([]map[string]any)[0]
			parameters, ok := declaration["parametersJsonSchema"].(map[string]any)
			if !ok {
				parameters, _ = declaration["parameters"].(map[string]any)
			}
			gotStrict := parameters["additionalProperties"] == false &&
				fmt.Sprint(parameters["required"]) == "[city units]"
			if gotStrict != tt.wantStrict {
				t.Fatalf("strict schema = %v, want %v: %#v", gotStrict, tt.wantStrict, parameters)
			}
			gotMode := ""
			if config, ok := payload["toolConfig"].(map[string]any); ok {
				gotMode, _ = config["functionCallingConfig"].(map[string]any)["mode"].(string)
			}
			if gotMode != tt.wantMode {
				t.Fatalf("mode = %q, want %q", gotMode, tt.wantMode)
			}
		})
	}
}

func TestGenerativePayloadRejectsUnconvertibleStrictSchema(t *testing.T) {
	t.Parallel()

	tool := sigma.Tool{
		Name:             "lookup",
		InputSchema:      sigma.Schema{"type": "object", "properties": map[string]any{"id": map[string]any{"$ref": "#/$defs/id"}}},
		ProviderMetadata: map[string]any{"strict": true},
	}
	_, err := generativePayload(sigma.Model{ID: "gemini-3-flash-preview", Provider: sigma.ProviderGoogle}, sigma.Request{
		Messages: []sigma.Message{sigma.UserText("hi")},
		Tools:    []sigma.Tool{tool},
	}, sigma.Options{})
	if err == nil {
		t.Fatal("generativePayload returned nil error for a strict schema with a reference")
	}
}
