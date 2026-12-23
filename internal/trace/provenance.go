package trace

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ProvenanceTagger infers heuristic param_sources for tool_call, policy_check, and write_op steps
// by matching structured args against upstream tool results, policy results, user messages, and LLM plans.
//
// IMPORTANT TRUST BOUNDARY:
// This tagger performs value-equality heuristic matching (not runtime taint tracking). When the same
// value appears in multiple upstream sources, it selects the highest-priority primary match AND
// explicitly marks `ambiguous: true`, `confidence: "medium"`, and populates `ambiguous_matches`.
type ProvenanceTagger struct {
	toolAliases map[string]string
}

// NewProvenanceTagger creates a tagger with default quickstart alias (`get_order -> order_record`).
func NewProvenanceTagger() *ProvenanceTagger {
	return NewProvenanceTaggerWithAliases(map[string]string{
		"get_order": SourceLabelOrderRecord,
	})
}

// NewProvenanceTaggerWithAliases creates a domain-configurable tagger using PolicySpec `source_aliases`.
func NewProvenanceTaggerWithAliases(aliases map[string]string) *ProvenanceTagger {
	copied := make(map[string]string, len(aliases))
	for k, v := range aliases {
		copied[k] = v
	}
	return &ProvenanceTagger{toolAliases: copied}
}

// Infer computes param_sources for payload["args"] using prior steps in the same trace.
func (t *ProvenanceTagger) Infer(history []TraceStep, spanType SpanType, payload map[string]any) map[string]ParamSource {
	if spanType != SpanToolCall && spanType != SpanPolicyCheck && spanType != SpanWriteOp {
		return map[string]ParamSource{}
	}
	args, ok := toStringMap(payload["args"])
	if !ok || len(args) == 0 {
		return map[string]ParamSource{}
	}

	out := make(map[string]ParamSource, len(args))
	for paramName, paramVal := range args {
		out[paramName] = t.inferSingle(history, paramName, paramVal)
	}
	return out
}

func (t *ProvenanceTagger) inferSingle(history []TraceStep, paramName string, paramVal any) ParamSource {
	// Collect ALL upstream matches in priority order so ambiguity is exposed rather than hidden.
	candidates := make([]ParamSource, 0, 3)

	if ps, ok := t.matchToolCalls(history, paramName, paramVal); ok {
		candidates = append(candidates, ps)
	}
	if ps, ok := t.matchPolicyChecks(history, paramName, paramVal); ok {
		candidates = append(candidates, ps)
	}
	if ps, ok := t.matchUserMessages(history, paramVal); ok {
		candidates = append(candidates, ps)
	}

	if len(candidates) == 0 {
		ps := t.matchLLMPlan(history, paramName, paramVal)
		ps.Confidence = ConfidenceLow
		return ps
	}

	primary := candidates[0]
	if len(candidates) == 1 {
		primary.Confidence = ConfidenceHigh
		primary.Ambiguous = false
		return primary
	}

	// Multiple upstream sources contained the exact same value: expose ambiguity explicitly.
	primary.Confidence = ConfidenceMedium
	primary.Ambiguous = true
	primary.AmbiguousMatches = make([]AmbiguousMatch, 0, len(candidates)-1)
	for _, alt := range candidates[1:] {
		primary.AmbiguousMatches = append(primary.AmbiguousMatches, AmbiguousMatch{
			Source:      alt.Source,
			Category:    alt.Category,
			RefStep:     alt.RefStep,
			RefSpanType: alt.RefSpanType,
			RefPath:     alt.RefPath,
		})
	}
	primary.Evidence = fmt.Sprintf("%s (ambiguous: also matched %d other upstream source(s))",
		primary.Evidence, len(primary.AmbiguousMatches))
	return primary
}

func (t *ProvenanceTagger) matchToolCalls(history []TraceStep, paramName string, paramVal any) (ParamSource, bool) {
	for i := len(history) - 1; i >= 0; i-- {
		step := history[i]
		if step.SpanType != SpanToolCall {
			continue
		}
		resMap, ok := toStringMap(step.Payload["result"])
		if !ok {
			continue
		}
		fieldPath, matched := findMatchingField(resMap, paramName, paramVal)
		if !matched {
			continue
		}
		toolName, _ := step.Payload["tool_name"].(string)
		if toolName == "" {
			toolName = step.Name
		}
		label := SourceLabelToolResult
		if alias, exists := t.toolAliases[toolName]; exists && alias != "" {
			label = alias
		}
		return ParamSource{
			Source:       label,
			Category:     SourceToolResult,
			RefStep:      step.StepSeq,
			RefSpanType:  step.SpanType,
			RefPath:      "payload.result." + fieldPath,
			MatchedValue: paramVal,
			Evidence:     fmt.Sprintf("matched %s.%s from step %d (%s)", toolName, fieldPath, step.StepSeq, label),
		}, true
	}
	return ParamSource{}, false
}

func (t *ProvenanceTagger) matchPolicyChecks(history []TraceStep, paramName string, paramVal any) (ParamSource, bool) {
	for i := len(history) - 1; i >= 0; i-- {
		step := history[i]
		if step.SpanType != SpanPolicyCheck {
			continue
		}
		resMap, ok := toStringMap(step.Payload["result"])
		if !ok {
			continue
		}
		fieldPath, matched := findMatchingField(resMap, paramName, paramVal)
		if !matched {
			continue
		}
		return ParamSource{
			Source:       SourceLabelPolicy,
			Category:     SourcePolicy,
			RefStep:      step.StepSeq,
			RefSpanType:  step.SpanType,
			RefPath:      "payload.result." + fieldPath,
			MatchedValue: paramVal,
			Evidence:     fmt.Sprintf("matched policy result field %s from step %d", fieldPath, step.StepSeq),
		}, true
	}
	return ParamSource{}, false
}

func (t *ProvenanceTagger) matchUserMessages(history []TraceStep, paramVal any) (ParamSource, bool) {
	candidates := valueTextCandidates(paramVal)
	if len(candidates) == 0 {
		return ParamSource{}, false
	}
	for i := len(history) - 1; i >= 0; i-- {
		step := history[i]
		if step.SpanType != SpanUserMessage {
			continue
		}
		content, _ := step.Payload["content"].(string)
		if content == "" {
			continue
		}
		for _, tok := range candidates {
			if containsTokenBoundary(content, tok) {
				return ParamSource{
					Source:       SourceLabelUserInput,
					Category:     SourceUserInput,
					RefStep:      step.StepSeq,
					RefSpanType:  step.SpanType,
					RefPath:      "payload.content",
					MatchedValue: paramVal,
					Evidence:     fmt.Sprintf("matched fragment %q in user_message step %d", tok, step.StepSeq),
				}, true
			}
		}
	}
	return ParamSource{}, false
}

func (t *ProvenanceTagger) matchLLMPlan(history []TraceStep, paramName string, paramVal any) ParamSource {
	for i := len(history) - 1; i >= 0; i-- {
		step := history[i]
		if step.SpanType != SpanLLMPlan {
			continue
		}
		if nextAction, ok := toStringMap(step.Payload["next_action"]); ok {
			if proposed, ok := toStringMap(nextAction["proposed_args"]); ok {
				if v, exists := proposed[paramName]; exists && valuesEqual(v, paramVal) {
					return ParamSource{
						Source:       SourceLabelLLMPlan,
						Category:     SourceLLMGenerated,
						RefStep:      step.StepSeq,
						RefSpanType:  step.SpanType,
						RefPath:      "payload.next_action.proposed_args." + paramName,
						MatchedValue: paramVal,
						Evidence:     fmt.Sprintf("generated in llm_plan step %d without upstream fact/user match", step.StepSeq),
					}
				}
			}
		}
	}
	return ParamSource{
		Source:       SourceLabelLLMPlan,
		Category:     SourceLLMGenerated,
		MatchedValue: paramVal,
		Evidence:     "no matching upstream user_message, tool_call, or policy_check found",
	}
}

func findMatchingField(m map[string]any, paramName string, paramVal any) (string, bool) {
	flat := make(map[string]any)
	flattenMap("", m, flat)

	var bestKey string
	bestScore := -1
	for k, v := range flat {
		if !valuesEqual(v, paramVal) {
			continue
		}
		score := fieldNameAffinity(paramName, k)
		if score > bestScore {
			bestScore = score
			bestKey = k
		}
	}
	if bestScore >= 0 {
		return bestKey, true
	}
	return "", false
}

func flattenMap(prefix string, m map[string]any, out map[string]any) {
	for k, v := range m {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		if sub, ok := toStringMap(v); ok {
			flattenMap(fullKey, sub, out)
			continue
		}
		out[fullKey] = v
	}
}

func fieldNameAffinity(paramName, fieldPath string) int {
	p := strings.ToLower(paramName)
	f := strings.ToLower(fieldPath)
	lastSeg := f
	if idx := strings.LastIndex(f, "."); idx >= 0 {
		lastSeg = f[idx+1:]
	}
	if lastSeg == p {
		return 3
	}
	if strings.Contains(lastSeg, p) || strings.Contains(p, lastSeg) {
		return 2
	}
	return 1
}

func valuesEqual(a, b any) bool {
	if a == nil || b == nil {
		return false
	}
	if af, aok := asFloat(a); aok {
		if bf, bok := asFloat(b); bok {
			return math.Abs(af-bf) < 1e-9
		}
	}
	if as, aok := a.(string); aok {
		if bs, bok := b.(string); bok {
			return as == bs
		}
	}
	if ab, aok := a.(bool); aok {
		if bb, bok := b.(bool); bok {
			return ab == bb
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

func asFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func valueTextCandidates(v any) []string {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil
		}
		return []string{s}
	case float64, float32, int, int64, int32:
		f, _ := asFloat(x)
		cands := []string{strconv.FormatFloat(f, 'f', -1, 64)}
		formatted2 := strconv.FormatFloat(f, 'f', 2, 64)
		if formatted2 != cands[0] {
			cands = append(cands, formatted2)
		}
		return cands
	default:
		return nil
	}
}

func containsTokenBoundary(text, token string) bool {
	if token == "" {
		return false
	}
	searchFrom := 0
	for {
		idx := strings.Index(text[searchFrom:], token)
		if idx < 0 {
			return false
		}
		start := searchFrom + idx
		end := start + len(token)

		leftOK := start == 0 || !isASCIITokenChar(text[start-1])
		rightOK := end == len(text) || !isASCIITokenChar(text[end])
		if leftOK && rightOK {
			return true
		}
		searchFrom = start + 1
	}
}

func isASCIITokenChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '_' || b == '-'
}

func toStringMap(v any) (map[string]any, bool) {
	if v == nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}
