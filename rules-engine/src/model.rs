use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::collections::HashMap;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ParamSource {
    #[serde(default)]
    pub source: String,
    #[serde(default)]
    pub category: String,
    #[serde(default)]
    pub confidence: Option<String>,
    #[serde(default)]
    pub ambiguous: bool,
    #[serde(default)]
    pub ambiguous_matches: Vec<Value>,
    #[serde(default)]
    pub ref_step: Option<u32>,
    #[serde(default)]
    pub ref_span_type: Option<String>,
    #[serde(default)]
    pub ref_path: Option<String>,
    #[serde(default)]
    pub matched_value: Option<Value>,
    #[serde(default)]
    pub evidence: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct TraceStep {
    #[serde(default)]
    pub trace_id: String,
    pub step_seq: u32,
    pub span_type: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub payload: Value,
    #[serde(default)]
    pub param_sources: HashMap<String, ParamSource>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Trace {
    pub trace_id: String,
    #[serde(default)]
    pub agent_id: String,
    #[serde(default)]
    pub case_label: String,
    #[serde(default)]
    pub initial_snapshot: Value,
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub steps: Vec<TraceStep>,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "UPPERCASE")]
pub enum Verdict {
    Pass,
    Block,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct FirstDeviation {
    pub step: u32,
    pub span_type: String,
    pub tool_name: String,
    pub policy_id: String,
    pub deviation_type: String,
    pub summary: String,
    pub evidence: Value,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct Violation {
    pub step: u32,
    pub policy_id: String,
    pub deviation_type: String,
    pub summary: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct AuditResult {
    pub trace_id: String,
    pub verdict: Verdict,
    pub evaluated_steps: usize,
    pub first_deviation: Option<FirstDeviation>,
    pub violations: Vec<Violation>,
}
