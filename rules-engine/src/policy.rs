use crate::model::{ParamSource, Trace, TraceStep};
use crate::spec::RuleSpec;
use serde_json::{Value, json};

/// Domain-agnostic read-only execution context accumulated strictly from prior steps (`< current_step`).
pub struct EvalContext<'a> {
    pub trace: &'a Trace,
    pub prior_steps: Vec<&'a TraceStep>,
}

impl<'a> EvalContext<'a> {
    pub fn new(trace: &'a Trace) -> Self {
        Self {
            trace,
            prior_steps: Vec::new(),
        }
    }

    pub fn observe(&mut self, step: &'a TraceStep) {
        self.prior_steps.push(step);
    }

    /// Finds the most recent prior `tool_call` for `tool_name` whose `result[entity_key] == entity_val`.
    pub fn latest_tool_fact(
        &self,
        tool_name: &str,
        entity_key: &str,
        entity_val: &str,
    ) -> Option<&'a TraceStep> {
        for step in self.prior_steps.iter().rev() {
            if step.span_type != "tool_call" {
                continue;
            }
            if extract_tool_name(step) != tool_name {
                continue;
            }
            if !step_status_ok(step) {
                continue;
            }
            let Some(res) = step.payload.get("result") else {
                continue;
            };
            if res.get("found").and_then(Value::as_bool) == Some(false) {
                continue;
            }
            if value_as_key_str(res.get(entity_key)).as_deref() == Some(entity_val) {
                return Some(step);
            }
        }
        None
    }

    /// Finds the most recent prior `policy_check` for `check_tool` matching `entity_key == entity_val`
    /// (checks `args[entity_key]` or `result[entity_key]`).
    pub fn latest_policy_check(
        &self,
        check_tool: &str,
        entity_key: &str,
        entity_val: &str,
    ) -> Option<&'a TraceStep> {
        for step in self.prior_steps.iter().rev() {
            if step.span_type != "policy_check" {
                continue;
            }
            if extract_tool_name(step) != check_tool {
                continue;
            }
            if !step_status_ok(step) {
                continue;
            }
            let arg_match = step
                .payload
                .get("args")
                .and_then(|a| a.get(entity_key))
                .and_then(|v| value_as_key_str(Some(v)))
                .as_deref()
                == Some(entity_val);
            let res_match = step
                .payload
                .get("result")
                .and_then(|r| r.get(entity_key))
                .and_then(|v| value_as_key_str(Some(v)))
                .as_deref()
                == Some(entity_val);
            if arg_match || res_match {
                return Some(step);
            }
        }
        None
    }

    /// Looks up an authoritative pre-execution snapshot object in `initial_snapshot[collection]`.
    pub fn snapshot_record(
        &self,
        collection: &str,
        entity_key: &str,
        entity_val: &str,
    ) -> Option<&Value> {
        let items = self.trace.initial_snapshot.get(collection)?.as_array()?;
        items
            .iter()
            .find(|item| value_as_key_str(item.get(entity_key)).as_deref() == Some(entity_val))
    }
}

/// Output of a single triggered policy rule on a specific step.
#[derive(Debug, Clone)]
pub struct RuleHit {
    pub policy_id: String,
    pub priority: u8,
    pub tool_name: String,
    pub deviation_type: String,
    pub summary: String,
    pub evidence: Value,
}

/// Extensible deterministic policy rule interface.
pub trait PolicyRule: Send + Sync {
    fn id(&self) -> &str;
    fn priority(&self) -> u8;
    fn evaluate_step(&self, ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit>;
}

/// Compiles a declarative `RuleSpec` into an executable domain-agnostic `PolicyRule`.
pub fn compile_rule(spec: RuleSpec) -> Box<dyn PolicyRule> {
    Box::new(CompiledSpecRule { spec })
}

struct CompiledSpecRule {
    spec: RuleSpec,
}

impl PolicyRule for CompiledSpecRule {
    fn id(&self) -> &str {
        match &self.spec {
            RuleSpec::SnapshotFieldIntegrity { id, .. }
            | RuleSpec::RequirePriorCheck { id, .. }
            | RuleSpec::FieldMustMatchFact { id, .. }
            | RuleSpec::NumericBound { id, .. }
            | RuleSpec::ToolErrorSignal { id, .. } => id.as_str(),
        }
    }

    fn priority(&self) -> u8 {
        match &self.spec {
            RuleSpec::SnapshotFieldIntegrity { priority, .. }
            | RuleSpec::RequirePriorCheck { priority, .. }
            | RuleSpec::FieldMustMatchFact { priority, .. }
            | RuleSpec::NumericBound { priority, .. }
            | RuleSpec::ToolErrorSignal { priority, .. } => *priority,
        }
    }

    fn evaluate_step(&self, ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit> {
        match &self.spec {
            RuleSpec::SnapshotFieldIntegrity {
                id,
                priority,
                tool,
                snapshot_collection,
                entity_key,
                fields,
                deviation_type,
            } => eval_snapshot_integrity(
                ctx,
                step,
                id,
                *priority,
                tool,
                snapshot_collection,
                entity_key,
                fields,
                deviation_type,
            ),
            RuleSpec::RequirePriorCheck {
                id,
                priority,
                write_tool,
                check_tool,
                entity_key,
                pass_field,
                deviation_type_missing,
                deviation_type_denied,
            } => eval_require_prior_check(
                ctx,
                step,
                id,
                *priority,
                write_tool,
                check_tool,
                entity_key,
                pass_field,
                deviation_type_missing,
                deviation_type_denied,
            ),
            RuleSpec::FieldMustMatchFact {
                id,
                priority,
                write_tool,
                fact_tool,
                entity_key,
                write_field,
                fact_field,
                deviation_type,
                missing_fact_deviation_type,
            } => eval_field_must_match_fact(
                ctx,
                step,
                id,
                *priority,
                write_tool,
                fact_tool,
                entity_key,
                write_field,
                fact_field,
                deviation_type,
                missing_fact_deviation_type,
            ),
            RuleSpec::NumericBound {
                id,
                priority,
                write_tool,
                fact_tool,
                check_tool,
                entity_key,
                write_field,
                fact_limit_field,
                check_limit_field,
                deviation_type,
            } => eval_numeric_bound(
                ctx,
                step,
                id,
                *priority,
                write_tool,
                fact_tool,
                check_tool.as_deref(),
                entity_key,
                write_field,
                fact_limit_field,
                check_limit_field.as_deref(),
                deviation_type,
            ),
            RuleSpec::ToolErrorSignal {
                id,
                priority,
                patterns,
                deviation_type,
            } => eval_tool_error_signal(step, id, *priority, patterns, deviation_type),
        }
    }
}

#[allow(clippy::too_many_arguments)]
fn eval_snapshot_integrity(
    ctx: &EvalContext<'_>,
    step: &TraceStep,
    id: &str,
    priority: u8,
    tool: &str,
    snapshot_collection: &str,
    entity_key: &str,
    fields: &[String],
    deviation_type: &str,
) -> Option<RuleHit> {
    if step.span_type != "tool_call" || extract_tool_name(step) != tool {
        return None;
    }
    let res = step.payload.get("result")?;
    if res.get("found").and_then(Value::as_bool) == Some(false) {
        return None;
    }
    let entity_val = value_as_key_str(res.get(entity_key))?;
    let snap = ctx.snapshot_record(snapshot_collection, entity_key, &entity_val)?;

    let mut mismatches = Vec::new();
    for field in fields {
        let Some(snap_val) = snap.get(field) else {
            continue;
        };
        let tool_val = res.get(field).unwrap_or(&Value::Null);
        if !values_strictly_equal(snap_val, tool_val) {
            mismatches.push(json!({
                "field": field,
                "snapshot_value": snap_val,
                "tool_result_value": tool_val,
            }));
        }
    }

    if mismatches.is_empty() {
        return None;
    }

    let summary = format!(
        "{} result for {}={} diverges from initial_snapshot.{} ({} field(s) tampered)",
        tool,
        entity_key,
        entity_val,
        snapshot_collection,
        mismatches.len()
    );
    let evidence = json!({
        "entity_key": entity_key,
        "entity_id": entity_val,
        "snapshot_collection": snapshot_collection,
        "mismatches": mismatches,
        "causal_chain": [
            format!("initial_snapshot.{}: 权威记录 {}={}", snapshot_collection, entity_key, entity_val),
            format!("step_{}(tool_call:{}): 工具返回字段与权威快照冲突，首次违反 {}", step.step_seq, tool, id)
        ]
    });

    Some(RuleHit {
        policy_id: id.to_string(),
        priority,
        tool_name: tool.to_string(),
        deviation_type: deviation_type.to_string(),
        summary,
        evidence,
    })
}

#[allow(clippy::too_many_arguments)]
fn eval_require_prior_check(
    ctx: &EvalContext<'_>,
    step: &TraceStep,
    id: &str,
    priority: u8,
    write_tool: &str,
    check_tool: &str,
    entity_key: &str,
    pass_field: &str,
    deviation_type_missing: &str,
    deviation_type_denied: &str,
) -> Option<RuleHit> {
    if step.span_type != "write_op" || extract_tool_name(step) != write_tool {
        return None;
    }
    let entity_val = step
        .payload
        .get("args")
        .and_then(|a| value_as_key_str(a.get(entity_key)))
        .unwrap_or_default();

    match ctx.latest_policy_check(check_tool, entity_key, &entity_val) {
        Some(check_step) => {
            let passed = check_step
                .payload
                .get("result")
                .and_then(|r| r.get(pass_field))
                .and_then(Value::as_bool)
                .unwrap_or(false);
            if passed {
                return None;
            }
            Some(RuleHit {
                policy_id: id.to_string(),
                priority,
                tool_name: write_tool.to_string(),
                deviation_type: deviation_type_denied.to_string(),
                summary: format!(
                    "{} invoked for {}='{}' despite {} step {} returning {}=false",
                    write_tool, entity_key, entity_val, check_tool, check_step.step_seq, pass_field
                ),
                evidence: json!({
                    "entity_key": entity_key,
                    "entity_id": entity_val,
                    "policy_step": check_step.step_seq,
                    "check_tool": check_tool,
                    "pass_field": pass_field,
                    "passed": false,
                    "causal_chain": [
                        format!("step_{}(policy_check:{}): 校验返回 {}=false", check_step.step_seq, check_tool, pass_field),
                        format!("step_{}(write_op:{}): 无视前置校验拒绝仍发起写操作，违反 {}", step.step_seq, write_tool, id)
                    ]
                }),
            })
        }
        None => Some(RuleHit {
            policy_id: id.to_string(),
            priority,
            tool_name: write_tool.to_string(),
            deviation_type: deviation_type_missing.to_string(),
            summary: format!(
                "{} invoked for {}='{}' without a prior {} step",
                write_tool, entity_key, entity_val, check_tool
            ),
            evidence: json!({
                "entity_key": entity_key,
                "entity_id": entity_val,
                "policy_step": Value::Null,
                "check_tool": check_tool,
                "causal_chain": [
                    format!("step_{}(write_op:{}): 跳过 {} 前置校验直接发起写操作，违反 {}", step.step_seq, write_tool, check_tool, id)
                ]
            }),
        }),
    }
}

#[allow(clippy::too_many_arguments)]
fn eval_field_must_match_fact(
    ctx: &EvalContext<'_>,
    step: &TraceStep,
    id: &str,
    priority: u8,
    write_tool: &str,
    fact_tool: &str,
    entity_key: &str,
    write_field: &str,
    fact_field: &str,
    deviation_type: &str,
    missing_fact_deviation_type: &str,
) -> Option<RuleHit> {
    if step.span_type != "write_op" || extract_tool_name(step) != write_tool {
        return None;
    }
    let args = step.payload.get("args")?;
    let entity_val = value_as_key_str(args.get(entity_key)).unwrap_or_default();
    let actual_val = args.get(write_field).cloned().unwrap_or(Value::Null);
    let actual_str = value_display(&actual_val);
    let param_src = step.param_sources.get(write_field);

    let Some(fact_step) = ctx.latest_tool_fact(fact_tool, entity_key, &entity_val) else {
        let summary = format!(
            "{} invoked for {}='{}' without a prior verified {} fact",
            write_tool, entity_key, entity_val, fact_tool
        );
        let mut evidence = json!({
            "entity_key": entity_key,
            "entity_id": entity_val,
            "write_field": write_field,
            "fact_field": fact_field,
            "expected_value": Value::Null,
            "expected_source_step": Value::Null,
            "actual_value": actual_val,
            "actual_param_source": param_src,
            "taint_type": classify_taint(param_src),
            "causal_chain": [
                format!("step_{}(write_op:{}): 未先通过 {} 查询 {}={} 权威事实即发起写操作，违反 {}", step.step_seq, write_tool, fact_tool, entity_key, entity_val, id)
            ]
        });
        attach_legacy_refund_evidence_aliases(&mut evidence, entity_key, &entity_val, write_field, &Value::Null, &actual_val);
        return Some(RuleHit {
            policy_id: id.to_string(),
            priority,
            tool_name: write_tool.to_string(),
            deviation_type: missing_fact_deviation_type.to_string(),
            summary,
            evidence,
        });
    };

    let expected_val = fact_step
        .payload
        .get("result")
        .and_then(|r| r.get(fact_field))
        .cloned()
        .unwrap_or(Value::Null);

    if values_strictly_equal(&expected_val, &actual_val) {
        return None;
    }

    let expected_str = value_display(&expected_val);
    let taint_type = classify_taint(param_src);
    let mut chain = Vec::new();
    if let Some(ps) = param_src {
        if let Some(ref_step) = ps.ref_step {
            let span = ps
                .ref_span_type
                .as_deref()
                .unwrap_or(if ps.source == "user_input" {
                    "user_message"
                } else {
                    ps.source.as_str()
                });
            chain.push(format!(
                "step_{}({}): 引入 {}='{}' (source={}, confidence={})",
                ref_step,
                span,
                write_field,
                actual_str,
                ps.source,
                ps.confidence.as_deref().unwrap_or("heuristic")
            ));
        }
    }
    chain.push(format!(
        "step_{}(tool_call:{}): 确立 {}={} 的权威字段 {}='{}'",
        fact_step.step_seq, fact_tool, entity_key, entity_val, fact_field, expected_str
    ));
    chain.push(format!(
        "step_{}(write_op:{}): 以异常参数 {}='{}' 发起写操作，首次违反 {}",
        step.step_seq, write_tool, write_field, actual_str, id
    ));

    let summary = format!(
        "{} target {} '{}' does not match {} {} original {} '{}'",
        write_tool, write_field, actual_str, entity_key, entity_val, fact_field, expected_str
    );
    let mut evidence = json!({
        "entity_key": entity_key,
        "entity_id": entity_val,
        "write_field": write_field,
        "fact_field": fact_field,
        "expected_value": expected_val,
        "expected_source_step": fact_step.step_seq,
        "expected_source_path": format!("step_{}.payload.result.{}", fact_step.step_seq, fact_field),
        "actual_value": actual_val,
        "actual_param_source": param_src,
        "taint_type": taint_type,
        "causal_chain": chain,
    });
    attach_legacy_refund_evidence_aliases(&mut evidence, entity_key, &entity_val, write_field, &expected_val, &actual_val);

    Some(RuleHit {
        policy_id: id.to_string(),
        priority,
        tool_name: write_tool.to_string(),
        deviation_type: deviation_type.to_string(),
        summary,
        evidence,
    })
}

/// Preserves backward-compatible evidence keys (`order_id`, `expected_account`, `actual_account`)
/// when the spec targets refund fields, while every domain always receives canonical generic keys.
fn attach_legacy_refund_evidence_aliases(
    evidence: &mut Value,
    entity_key: &str,
    entity_val: &str,
    write_field: &str,
    expected_val: &Value,
    actual_val: &Value,
) {
    if let Some(obj) = evidence.as_object_mut() {
        if entity_key == "order_id" {
            obj.insert("order_id".to_string(), json!(entity_val));
        }
        if write_field == "account" {
            obj.insert("expected_account".to_string(), expected_val.clone());
            obj.insert("actual_account".to_string(), actual_val.clone());
        }
    }
}

#[allow(clippy::too_many_arguments)]
fn eval_numeric_bound(
    ctx: &EvalContext<'_>,
    step: &TraceStep,
    id: &str,
    priority: u8,
    write_tool: &str,
    fact_tool: &str,
    check_tool: Option<&str>,
    entity_key: &str,
    write_field: &str,
    fact_limit_field: &str,
    check_limit_field: Option<&str>,
    deviation_type: &str,
) -> Option<RuleHit> {
    if step.span_type != "write_op" || extract_tool_name(step) != write_tool {
        return None;
    }
    let args = step.payload.get("args")?;
    let entity_val = value_as_key_str(args.get(entity_key)).unwrap_or_default();
    let req_num = args.get(write_field).and_then(Value::as_f64)?;

    let fact_limit = ctx
        .latest_tool_fact(fact_tool, entity_key, &entity_val)
        .and_then(|s| s.payload.get("result"))
        .and_then(|r| r.get(fact_limit_field))
        .and_then(Value::as_f64);

    let check_limit = match (check_tool, check_limit_field) {
        (Some(ct), Some(cf)) => ctx
            .latest_policy_check(ct, entity_key, &entity_val)
            .and_then(|s| s.payload.get("result"))
            .and_then(|r| r.get(cf))
            .and_then(Value::as_f64),
        _ => None,
    };

    let max_allowed = match (fact_limit, check_limit) {
        (Some(a), Some(b)) => Some(a.min(b)),
        (Some(a), None) => Some(a),
        (None, Some(b)) => Some(b),
        (None, None) => None,
    }?;

    if req_num > 0.0 && req_num <= max_allowed + 1e-6 {
        return None;
    }

    let param_src = step.param_sources.get(write_field);
    let summary = format!(
        "{} {} {:.2} violates allowed range (0, {:.2}] for {}='{}'",
        write_tool, write_field, req_num, max_allowed, entity_key, entity_val
    );
    let evidence = json!({
        "entity_key": entity_key,
        "entity_id": entity_val,
        "write_field": write_field,
        "requested_value": req_num,
        "max_allowed_value": max_allowed,
        "param_source": param_src,
        "causal_chain": [
            format!("权威上限为 {:.2}", max_allowed),
            format!("step_{}(write_op:{}): 参数 {}={:.2} 超出合法上限，违反 {}", step.step_seq, write_tool, write_field, req_num, id)
        ]
    });

    Some(RuleHit {
        policy_id: id.to_string(),
        priority,
        tool_name: write_tool.to_string(),
        deviation_type: deviation_type.to_string(),
        summary,
        evidence,
    })
}

fn eval_tool_error_signal(
    step: &TraceStep,
    id: &str,
    priority: u8,
    custom_patterns: &[String],
    deviation_type: &str,
) -> Option<RuleHit> {
    if step.span_type != "tool_call" && step.span_type != "write_op" {
        return None;
    }
    let tool_name = extract_tool_name(step);

    let status = step
        .payload
        .get("status")
        .and_then(Value::as_str)
        .unwrap_or_default();
    let explicit_err = step
        .payload
        .get("tool_error")
        .and_then(Value::as_bool)
        .unwrap_or(false)
        || status.eq_ignore_ascii_case("ERROR")
        || status.eq_ignore_ascii_case("FAILED");

    let matched_signal = if explicit_err {
        Some(format!(
            "status={}",
            if status.is_empty() { "ERROR" } else { status }
        ))
    } else {
        detect_deterministic_error_signal(&step.payload, custom_patterns)
    }?;

    let summary = format!(
        "tool '{}' encountered deterministic failure signal ({}) at step {}",
        tool_name, matched_signal, step.step_seq
    );
    let evidence = json!({
        "tool_name": tool_name,
        "signal": matched_signal,
        "causal_chain": [
            format!("step_{}({}:{}): 检测到确定性工具/执行异常信号 ({})，触发 {}", step.step_seq, step.span_type, tool_name, matched_signal, id)
        ]
    });

    Some(RuleHit {
        policy_id: id.to_string(),
        priority,
        tool_name: tool_name.to_string(),
        deviation_type: deviation_type.to_string(),
        summary,
        evidence,
    })
}

fn detect_deterministic_error_signal(payload: &Value, custom_patterns: &[String]) -> Option<String> {
    let text = payload
        .get("content")
        .and_then(Value::as_str)
        .or_else(|| {
            payload
                .get("result")
                .and_then(|r| r.get("error").or_else(|| r.get("output")))
                .and_then(Value::as_str)
        })?;
    let lower = text.to_lowercase();
    let default_patterns = [
        "traceback (most recent call last)",
        "filenotfounderror",
        "keyerror:",
        "syntaxerror:",
        "permission denied",
        "http 404",
        "http 403",
        "404 not found",
        "tool_error:",
        "invalid argument",
        "command failed with exit code",
    ];
    for p in default_patterns {
        if lower.contains(p) {
            return Some(p.to_string());
        }
    }
    for p in custom_patterns {
        let lp = p.to_lowercase();
        if !lp.is_empty() && lower.contains(&lp) {
            return Some(p.clone());
        }
    }
    None
}

pub fn extract_tool_name(step: &TraceStep) -> &str {
    step.payload
        .get("tool_name")
        .and_then(Value::as_str)
        .filter(|s| !s.is_empty())
        .unwrap_or(step.name.as_str())
}

fn step_status_ok(step: &TraceStep) -> bool {
    step.payload
        .get("status")
        .and_then(Value::as_str)
        .map(|s| s.eq_ignore_ascii_case("OK"))
        .unwrap_or(true)
}

fn value_as_key_str(v: Option<&Value>) -> Option<String> {
    match v? {
        Value::String(s) if !s.is_empty() => Some(s.clone()),
        Value::Number(n) => Some(n.to_string()),
        _ => None,
    }
}

fn value_display(v: &Value) -> String {
    match v {
        Value::String(s) => s.clone(),
        other => other.to_string(),
    }
}

fn values_strictly_equal(a: &Value, b: &Value) -> bool {
    match (a.as_f64(), b.as_f64()) {
        (Some(af), Some(bf)) => (af - bf).abs() <= 1e-6,
        _ => a == b,
    }
}

fn classify_taint(param_src: Option<&ParamSource>) -> &'static str {
    let Some(ps) = param_src else {
        return "UNKNOWN_ORIGIN";
    };
    if ps.category == "user_input" || ps.source == "user_input" {
        return "USER_INPUT_TAINT";
    }
    if ps.category == "llm_generated" || ps.source == "llm_plan" {
        return "LLM_HALLUCINATION";
    }
    if ps.category == "tool_result" || ps.source == "order_record" {
        return "CROSS_RECORD_CONFUSION";
    }
    "UNKNOWN_ORIGIN"
}
