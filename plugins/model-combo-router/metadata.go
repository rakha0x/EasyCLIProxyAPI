package main

import "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

func registration() any {
	return struct {
		SchemaVersion uint32             `json:"schema_version"`
		Metadata      pluginapi.Metadata `json:"metadata"`
		Capabilities  map[string]any     `json:"capabilities"`
	}{6, pluginapi.Metadata{Name: "model-combo-router", Version: "0.1.0", Author: "EasyCLIProxyAPI", GitHubRepository: "https://github.com/router-for-me/EasyCLIProxyAPI", ConfigFields: []pluginapi.ConfigField{
		{Name: "enabled", Type: "boolean", Description: "Enable combo routing. When false every request bypasses the plugin"},
		{Name: "priority", Type: "integer", Description: "Router priority among model_router plugins"},
		{Name: "combos", Type: "array", Description: `Combos: [{"name":"premium-coding","strategy":"fallback|round-robin","sticky_limit":1,"models":[{"provider":"codex","model":"gpt-5.2-codex"}]}]`},
		{Name: "fallback", Type: "object", Description: `Fallback policy: {"enabled":true,"cooldown_seconds":60,"fallback_on_status":[401,403,408,409,429,500,502,503,504],"no_fallback_on_status":[400,404,422]}`},
	}}, map[string]any{
		"model_router": true, "executor": true, "management_api": true,
		"executor_input_formats":  []string{"openai", "openai-response", "claude", "gemini", "codex", "antigravity"},
		"executor_output_formats": []string{"openai", "openai-response", "claude", "gemini", "codex", "antigravity"},
	}}
}
