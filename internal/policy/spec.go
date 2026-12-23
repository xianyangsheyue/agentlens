package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// RuleSpec mirrors the declarative Rust RuleSpec JSON format.
type RuleSpec struct {
	ID         string `json:"id"`
	Priority   int    `json:"priority"`
	Kind       string `json:"kind"`
	Tool       string `json:"tool,omitempty"`
	WriteTool  string `json:"write_tool,omitempty"`
	CheckTool  string `json:"check_tool,omitempty"`
	FactTool   string `json:"fact_tool,omitempty"`
	EntityKey  string `json:"entity_key,omitempty"`
	WriteField string `json:"write_field,omitempty"`
	FactField  string `json:"fact_field,omitempty"`
}

// Spec represents a data-driven domain policy pack (e.g. policies/refund.json or policies/deploy.json).
type Spec struct {
	SpecVersion   string            `json:"spec_version"`
	Name          string            `json:"name"`
	Description   string            `json:"description,omitempty"`
	SourceAliases map[string]string `json:"source_aliases,omitempty"`
	Rules         []RuleSpec        `json:"rules"`
}

// LoadFile loads and parses a PolicySpec JSON file (stripping optional UTF-8 BOM).
func LoadFile(path string) (Spec, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Spec{}, fmt.Errorf("read policy spec %s: %w", path, err)
	}
	trimmed := strings.TrimPrefix(string(raw), "\uFEFF")
	var spec Spec
	if err := json.Unmarshal([]byte(trimmed), &spec); err != nil {
		return Spec{}, fmt.Errorf("parse policy spec %s: %w", path, err)
	}
	return spec, nil
}

// WriteTools returns all write_op tool names referenced by rules in this policy pack.
func (s Spec) WriteTools() map[string]bool {
	out := make(map[string]bool)
	for _, r := range s.Rules {
		if r.WriteTool != "" {
			out[r.WriteTool] = true
		}
	}
	return out
}

// PolicyTools returns all policy_check tool names referenced by rules in this policy pack.
func (s Spec) PolicyTools() map[string]bool {
	out := make(map[string]bool)
	for _, r := range s.Rules {
		if r.CheckTool != "" {
			out[r.CheckTool] = true
		}
	}
	return out
}
