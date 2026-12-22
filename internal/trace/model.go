package trace

import "time"

// SpanType represents the five canonical span categories defined in docs/trace-model.md.
type SpanType string

const (
	SpanUserMessage SpanType = "user_message"
	SpanLLMPlan     SpanType = "llm_plan"
	SpanToolCall    SpanType = "tool_call"
	SpanPolicyCheck SpanType = "policy_check"
	SpanWriteOp     SpanType = "write_op"
)

// SourceType identifies the canonical provenance category of a tool parameter.
type SourceType string

const (
	SourceUserInput    SourceType = "user_input"
	SourceToolResult   SourceType = "tool_result"
	SourcePolicy       SourceType = "policy"
	SourceLLMGenerated SourceType = "llm_generated"
)

// Semantic source labels aligned with Stage 2 acceptance and business readability.
const (
	SourceLabelOrderRecord = "order_record"
	SourceLabelUserInput   = "user_input"
	SourceLabelPolicy      = "policy"
	SourceLabelLLMPlan     = "llm_plan"
	SourceLabelToolResult  = "tool_result"
)

// ParamSource tracks provenance for a single tool parameter.
// Source gives the human/domain-readable origin (e.g. "order_record", "user_input", "llm_plan", "policy"),
// while Category normalizes it into the four engine-level provenance classes.
type ParamSource struct {
	Source       string     `json:"source"`
	Category     SourceType `json:"category"`
	RefStep      int        `json:"ref_step,omitempty"`
	RefSpanType  SpanType   `json:"ref_span_type,omitempty"`
	RefPath      string     `json:"ref_path,omitempty"`
	MatchedValue any        `json:"matched_value,omitempty"`
	Evidence     string     `json:"evidence,omitempty"`
}

// Trace represents one complete Agent execution.
type Trace struct {
	TraceID            string         `json:"trace_id"`
	AgentID            string         `json:"agent_id"`
	CaseLabel          string         `json:"case_label,omitempty"`
	InitialSnapshot    map[string]any `json:"initial_snapshot"`
	Status             string         `json:"status"`
	Verdict            string         `json:"verdict"`
	FirstDeviationStep *int           `json:"first_deviation_step"`
	CreatedAt          time.Time      `json:"created_at"`
	Steps              []TraceStep    `json:"steps,omitempty"`
}

// TraceStep represents one ordered atomic event in a Trace.
type TraceStep struct {
	TraceID      string                 `json:"trace_id"`
	StepSeq      int                    `json:"step_seq"`
	SpanType     SpanType               `json:"span_type"`
	Name         string                 `json:"name"`
	Payload      map[string]any         `json:"payload"`
	ParamSources map[string]ParamSource `json:"param_sources"`
	CreatedAt    time.Time              `json:"created_at"`
}
