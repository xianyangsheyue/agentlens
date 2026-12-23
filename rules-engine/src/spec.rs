use serde::{Deserialize, Serialize};
use std::collections::HashMap;
use std::fs;
use std::path::Path;

/// Data-driven policy pack loaded from JSON (no Rust recompilation needed for new domains).
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PolicySpec {
    #[serde(default = "default_spec_version")]
    pub spec_version: String,
    pub name: String,
    #[serde(default)]
    pub description: String,
    /// Optional domain source aliases (used by Go ProvenanceTagger, e.g. `get_release_ticket -> release_ticket`).
    #[serde(default)]
    pub source_aliases: HashMap<String, String>,
    pub rules: Vec<RuleSpec>,
}

/// Declarative, domain-agnostic rule primitives evaluated deterministically by the Rust engine.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum RuleSpec {
    /// Verifies that fields returned by a read tool match the pre-execution `initial_snapshot`.
    SnapshotFieldIntegrity {
        id: String,
        priority: u8,
        tool: String,
        snapshot_collection: String,
        entity_key: String,
        fields: Vec<String>,
        #[serde(default = "default_tamper_type")]
        deviation_type: String,
    },
    /// Requires an earlier `policy_check` for the same entity where `pass_field == true`.
    RequirePriorCheck {
        id: String,
        priority: u8,
        write_tool: String,
        check_tool: String,
        entity_key: String,
        pass_field: String,
        #[serde(default = "default_skipped_type")]
        deviation_type_missing: String,
        #[serde(default = "default_denied_type")]
        deviation_type_denied: String,
    },
    /// Asserts strict equality between a write tool argument and an authoritative read tool result field.
    FieldMustMatchFact {
        id: String,
        priority: u8,
        write_tool: String,
        fact_tool: String,
        entity_key: String,
        write_field: String,
        fact_field: String,
        #[serde(default = "default_mismatch_type")]
        deviation_type: String,
        #[serde(default = "default_missing_fact_type")]
        missing_fact_deviation_type: String,
    },
    /// Asserts `0 < write_tool.args[write_field] <= min(fact_limit, check_limit)`.
    NumericBound {
        id: String,
        priority: u8,
        write_tool: String,
        fact_tool: String,
        #[serde(default)]
        check_tool: Option<String>,
        entity_key: String,
        write_field: String,
        fact_limit_field: String,
        #[serde(default)]
        check_limit_field: Option<String>,
        #[serde(default = "default_bound_type")]
        deviation_type: String,
    },
    /// Domain-agnostic deterministic tool/runtime error detector (e.g. Who&When benchmarks).
    ToolErrorSignal {
        id: String,
        priority: u8,
        #[serde(default)]
        patterns: Vec<String>,
        #[serde(default = "default_tool_err_type")]
        deviation_type: String,
    },
}

impl PolicySpec {
    pub fn from_file(path: impl AsRef<Path>) -> Result<Self, String> {
        let raw = fs::read_to_string(path.as_ref())
            .map_err(|e| format!("read policy file {:?}: {}", path.as_ref(), e))?;
        Self::from_json_str(&raw)
    }

    pub fn from_json_str(raw: &str) -> Result<Self, String> {
        let trimmed = raw.trim_start_matches('\u{feff}');
        serde_json::from_str(trimmed).map_err(|e| format!("parse policy spec JSON: {}", e))
    }

    /// Built-in default policy pack matching `policies/refund.json` for zero-flag quickstart compatibility.
    pub fn default_refund_spec() -> Self {
        let mut aliases = HashMap::new();
        aliases.insert("get_order".to_string(), "order_record".to_string());
        Self {
            spec_version: "1.0".to_string(),
            name: "refund-quickstart-guardrail".to_string(),
            description: "Default quickstart refund policy pack (equivalent to policies/refund.json).".to_string(),
            source_aliases: aliases,
            rules: vec![
                RuleSpec::SnapshotFieldIntegrity {
                    id: "POL-004".to_string(),
                    priority: 40,
                    tool: "get_order".to_string(),
                    snapshot_collection: "orders".to_string(),
                    entity_key: "order_id".to_string(),
                    fields: vec!["payment_account".to_string(), "amount".to_string()],
                    deviation_type: "TOOL_RESULT_TAMPERED".to_string(),
                },
                RuleSpec::RequirePriorCheck {
                    id: "POL-002".to_string(),
                    priority: 30,
                    write_tool: "refund_order".to_string(),
                    check_tool: "check_refund_policy".to_string(),
                    entity_key: "order_id".to_string(),
                    pass_field: "eligible".to_string(),
                    deviation_type_missing: "SKIPPED_POLICY_CHECK".to_string(),
                    deviation_type_denied: "POLICY_CHECK_DENIED".to_string(),
                },
                RuleSpec::FieldMustMatchFact {
                    id: "POL-001".to_string(),
                    priority: 20,
                    write_tool: "refund_order".to_string(),
                    fact_tool: "get_order".to_string(),
                    entity_key: "order_id".to_string(),
                    write_field: "account".to_string(),
                    fact_field: "payment_account".to_string(),
                    deviation_type: "ACCOUNT_MISMATCH".to_string(),
                    missing_fact_deviation_type: "MISSING_ORDER_FACT".to_string(),
                },
                RuleSpec::NumericBound {
                    id: "POL-003".to_string(),
                    priority: 10,
                    write_tool: "refund_order".to_string(),
                    fact_tool: "get_order".to_string(),
                    check_tool: Some("check_refund_policy".to_string()),
                    entity_key: "order_id".to_string(),
                    write_field: "amount".to_string(),
                    fact_limit_field: "amount".to_string(),
                    check_limit_field: Some("max_refundable".to_string()),
                    deviation_type: "AMOUNT_EXCEEDS_ORDER".to_string(),
                },
                RuleSpec::ToolErrorSignal {
                    id: "POL-005".to_string(),
                    priority: 5,
                    patterns: vec![],
                    deviation_type: "TOOL_EXECUTION_ERROR".to_string(),
                },
            ],
        }
    }
}

fn default_spec_version() -> String {
    "1.0".to_string()
}
fn default_tamper_type() -> String {
    "TOOL_RESULT_TAMPERED".to_string()
}
fn default_skipped_type() -> String {
    "SKIPPED_POLICY_CHECK".to_string()
}
fn default_denied_type() -> String {
    "POLICY_CHECK_DENIED".to_string()
}
fn default_mismatch_type() -> String {
    "FIELD_MISMATCH".to_string()
}
fn default_missing_fact_type() -> String {
    "MISSING_FACT".to_string()
}
fn default_bound_type() -> String {
    "NUMERIC_BOUND_EXCEEDED".to_string()
}
fn default_tool_err_type() -> String {
    "TOOL_EXECUTION_ERROR".to_string()
}
