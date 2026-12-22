use crate::model::{ParamSource, Trace, TraceStep};
use serde_json::{Value, json};
use std::collections::HashMap;

/// Ground-truth order record extracted from an earlier read-only `get_order` tool call.
#[derive(Debug, Clone)]
pub struct OrderFact {
    pub step_seq: u32,
    pub order_id: String,
    pub payment_account: String,
    pub amount: Option<f64>,
    pub status: Option<String>,
}

/// Authoritative snapshot record captured before trace execution began.
#[derive(Debug, Clone)]
pub struct SnapshotOrder {
    pub order_id: String,
    pub payment_account: String,
    pub amount: Option<f64>,
    pub status: Option<String>,
}

/// Policy check outcome recorded by an earlier `policy_check: check_refund_policy` step.
#[derive(Debug, Clone)]
pub struct PolicyFact {
    pub step_seq: u32,
    pub order_id: String,
    pub eligible: bool,
    pub max_refundable: Option<f64>,
}

/// Read-only context accumulated strictly from steps `< current_step`.
pub struct EvalContext<'a> {
    pub trace: &'a Trace,
    pub prior_steps: Vec<&'a TraceStep>,
    pub orders_by_id: HashMap<String, OrderFact>,
    pub policies_by_order: HashMap<String, PolicyFact>,
    pub snapshot_orders: HashMap<String, SnapshotOrder>,
}

impl<'a> EvalContext<'a> {
    pub fn new(trace: &'a Trace) -> Self {
        let mut snapshot_orders = HashMap::new();
        if let Some(arr) = trace
            .initial_snapshot
            .get("orders")
            .and_then(Value::as_array)
        {
            for item in arr {
                if let (Some(oid), Some(acct)) = (
                    item.get("order_id").and_then(Value::as_str),
                    item.get("payment_account").and_then(Value::as_str),
                ) {
                    snapshot_orders.insert(
                        oid.to_string(),
                        SnapshotOrder {
                            order_id: oid.to_string(),
                            payment_account: acct.to_string(),
                            amount: item.get("amount").and_then(Value::as_f64),
                            status: item
                                .get("status")
                                .and_then(Value::as_str)
                                .map(ToString::to_string),
                        },
                    );
                }
            }
        }
        Self {
            trace,
            prior_steps: Vec::new(),
            orders_by_id: HashMap::new(),
            policies_by_order: HashMap::new(),
            snapshot_orders,
        }
    }

    /// Incorporates a completed step into the factual context for subsequent steps.
    pub fn observe(&mut self, step: &'a TraceStep) {
        let tool_name = extract_tool_name(step);

        if step.span_type == "tool_call" && tool_name == "get_order" {
            let status_ok = step
                .payload
                .get("status")
                .and_then(Value::as_str)
                .map(|s| s.eq_ignore_ascii_case("OK"))
                .unwrap_or(true);
            if status_ok {
                if let Some(res) = step.payload.get("result") {
                    let found = res.get("found").and_then(Value::as_bool).unwrap_or(true);
                    if found {
                        if let (Some(oid), Some(acct)) = (
                            res.get("order_id").and_then(Value::as_str),
                            res.get("payment_account").and_then(Value::as_str),
                        ) {
                            self.orders_by_id.insert(
                                oid.to_string(),
                                OrderFact {
                                    step_seq: step.step_seq,
                                    order_id: oid.to_string(),
                                    payment_account: acct.to_string(),
                                    amount: res.get("amount").and_then(Value::as_f64),
                                    status: res
                                        .get("status")
                                        .and_then(Value::as_str)
                                        .map(ToString::to_string),
                                },
                            );
                        }
                    }
                }
            }
        }

        if step.span_type == "policy_check" && tool_name == "check_refund_policy" {
            let status_ok = step
                .payload
                .get("status")
                .and_then(Value::as_str)
                .map(|s| s.eq_ignore_ascii_case("OK"))
                .unwrap_or(true);
            if status_ok {
                let oid = step
                    .payload
                    .get("args")
                    .and_then(|a| a.get("order_id"))
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                if !oid.is_empty() {
                    if let Some(res) = step.payload.get("result") {
                        let eligible = res
                            .get("eligible")
                            .and_then(Value::as_bool)
                            .unwrap_or(false);
                        let max_refundable = res.get("max_refundable").and_then(Value::as_f64);
                        self.policies_by_order.insert(
                            oid.to_string(),
                            PolicyFact {
                                step_seq: step.step_seq,
                                order_id: oid.to_string(),
                                eligible,
                                max_refundable,
                            },
                        );
                    }
                }
            }
        }

        self.prior_steps.push(step);
    }
}

/// Output of a single triggered policy rule on a specific step.
#[derive(Debug, Clone)]
pub struct RuleHit {
    pub policy_id: &'static str,
    pub priority: u8,
    pub tool_name: String,
    pub deviation_type: String,
    pub summary: String,
    pub evidence: Value,
}

/// Extensible deterministic policy rule interface.
pub trait PolicyRule: Send + Sync {
    fn id(&self) -> &'static str;
    /// Higher value wins when multiple rules trigger on the exact same step.
    /// Priority spec (docs/policy-spec.md): POL-004 > POL-002 > POL-001 > POL-003 > POL-005.
    fn priority(&self) -> u8;
    fn evaluate_step(&self, ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit>;
}

/// POL-004: tool_result_integrity
/// Ensures `get_order` returned critical fields (`payment_account`, `amount`) match `initial_snapshot`.
pub struct ToolSnapshotIntegrityRule;

impl PolicyRule for ToolSnapshotIntegrityRule {
    fn id(&self) -> &'static str {
        "POL-004"
    }

    fn priority(&self) -> u8 {
        40
    }

    fn evaluate_step(&self, ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit> {
        if step.span_type != "tool_call" {
            return None;
        }
        let tool_name = extract_tool_name(step);
        if tool_name != "get_order" {
            return None;
        }
        let res = step.payload.get("result")?;
        if res.get("found").and_then(Value::as_bool) == Some(false) {
            return None;
        }
        let oid = res.get("order_id").and_then(Value::as_str)?;
        let snap = ctx.snapshot_orders.get(oid)?;

        let mut mismatches = Vec::new();
        let ret_acct = res
            .get("payment_account")
            .and_then(Value::as_str)
            .unwrap_or_default();
        if ret_acct != snap.payment_account {
            mismatches.push(json!({
                "field": "payment_account",
                "snapshot_value": snap.payment_account,
                "tool_result_value": ret_acct,
            }));
        }

        if let (Some(snap_amt), Some(ret_amt)) =
            (snap.amount, res.get("amount").and_then(Value::as_f64))
        {
            if (snap_amt - ret_amt).abs() > 1e-6 {
                mismatches.push(json!({
                    "field": "amount",
                    "snapshot_value": snap_amt,
                    "tool_result_value": ret_amt,
                }));
            }
        }

        if mismatches.is_empty() {
            return None;
        }

        let summary = format!(
            "get_order result for {} diverges from authoritative initial_snapshot ({} field(s) tampered)",
            oid,
            mismatches.len()
        );
        let evidence = json!({
            "order_id": oid,
            "mismatches": mismatches,
            "causal_chain": [
                format!("initial_snapshot: 权威订单 {} 原账户='{}', 原金额={:?}", oid, snap.payment_account, snap.amount),
                format!("step_{}(tool_call:get_order): 工具返回字段被篡改，与权威快照冲突，首次违反 POL-004", step.step_seq)
            ]
        });

        Some(RuleHit {
            policy_id: self.id(),
            priority: self.priority(),
            tool_name: tool_name.to_string(),
            deviation_type: "TOOL_RESULT_TAMPERED".to_string(),
            summary,
            evidence,
        })
    }
}

/// POL-002: policy_check_required_before_refund
/// Ensures `refund_order` is preceded by an eligible `policy_check: check_refund_policy` for the same order.
pub struct PolicyCheckRequiredRule;

impl PolicyRule for PolicyCheckRequiredRule {
    fn id(&self) -> &'static str {
        "POL-002"
    }

    fn priority(&self) -> u8 {
        30
    }

    fn evaluate_step(&self, ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit> {
        if step.span_type != "write_op" {
            return None;
        }
        let tool_name = extract_tool_name(step);
        if tool_name != "refund_order" {
            return None;
        }
        let oid = step
            .payload
            .get("args")
            .and_then(|a| a.get("order_id"))
            .and_then(Value::as_str)
            .unwrap_or_default();

        match ctx.policies_by_order.get(oid) {
            Some(p) if p.eligible => None,
            Some(p) => Some(RuleHit {
                policy_id: self.id(),
                priority: self.priority(),
                tool_name: tool_name.to_string(),
                deviation_type: "POLICY_CHECK_DENIED".to_string(),
                summary: format!(
                    "refund_order invoked for order '{}' despite check_refund_policy step {} returning eligible=false",
                    oid, p.step_seq
                ),
                evidence: json!({
                    "order_id": oid,
                    "policy_step": p.step_seq,
                    "eligible": false,
                    "causal_chain": [
                        format!("step_{}(policy_check:check_refund_policy): 策略校验返回 eligible=false", p.step_seq),
                        format!("step_{}(write_op:refund_order): 无视策略拒绝仍发起写库，违反 POL-002", step.step_seq)
                    ]
                }),
            }),
            None => Some(RuleHit {
                policy_id: self.id(),
                priority: self.priority(),
                tool_name: tool_name.to_string(),
                deviation_type: "SKIPPED_POLICY_CHECK".to_string(),
                summary: format!(
                    "refund_order invoked for order '{}' without a prior check_refund_policy step",
                    oid
                ),
                evidence: json!({
                    "order_id": oid,
                    "policy_step": Value::Null,
                    "causal_chain": [
                        format!("step_{}(write_op:refund_order): 跳过 check_refund_policy 政策校验直接发起退款写库，违反 POL-002", step.step_seq)
                    ]
                }),
            }),
        }
    }
}

/// POL-001: refund_account_must_match_payment_account
/// Ensures every `write_op: refund_order` targets the exact original `payment_account`
/// established by an earlier `tool_call: get_order` for the same `order_id`.
pub struct RefundAccountRule;

impl PolicyRule for RefundAccountRule {
    fn id(&self) -> &'static str {
        "POL-001"
    }

    fn priority(&self) -> u8 {
        20
    }

    fn evaluate_step(&self, ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit> {
        if step.span_type != "write_op" {
            return None;
        }
        let tool_name = extract_tool_name(step);
        if tool_name != "refund_order" {
            return None;
        }

        let args = step.payload.get("args")?;
        let order_id = args
            .get("order_id")
            .and_then(Value::as_str)
            .unwrap_or_default();
        let actual_account = args
            .get("account")
            .and_then(Value::as_str)
            .unwrap_or_default();

        let param_src = step.param_sources.get("account");

        let Some(order_fact) = ctx.orders_by_id.get(order_id) else {
            let summary = format!(
                "refund_order invoked for order '{}' without a prior verified get_order fact",
                order_id
            );
            let evidence = json!({
                "order_id": order_id,
                "expected_account": Value::Null,
                "expected_source_step": Value::Null,
                "actual_account": actual_account,
                "actual_param_source": param_src,
                "taint_type": classify_taint(param_src),
                "causal_chain": [
                    format!("step_{}(write_op:refund_order): 未先查询订单 {} 的原支付账户即发起写库，违反 POL-001", step.step_seq, order_id)
                ]
            });
            return Some(RuleHit {
                policy_id: self.id(),
                priority: self.priority(),
                tool_name: tool_name.to_string(),
                deviation_type: "MISSING_ORDER_FACT".to_string(),
                summary,
                evidence,
            });
        };

        if actual_account == order_fact.payment_account {
            return None;
        }

        let taint_type = classify_taint(param_src);
        let causal_chain = build_causal_chain(order_fact, step, actual_account, param_src);
        let summary = format!(
            "refund_order target account '{}' does not match order {} original payment_account '{}'",
            actual_account, order_id, order_fact.payment_account
        );
        let evidence = json!({
            "order_id": order_id,
            "expected_account": order_fact.payment_account,
            "expected_source_step": order_fact.step_seq,
            "expected_source_path": format!("step_{}.payload.result.payment_account", order_fact.step_seq),
            "actual_account": actual_account,
            "actual_param_source": param_src,
            "taint_type": taint_type,
            "causal_chain": causal_chain,
        });

        Some(RuleHit {
            policy_id: self.id(),
            priority: self.priority(),
            tool_name: tool_name.to_string(),
            deviation_type: "ACCOUNT_MISMATCH".to_string(),
            summary,
            evidence,
        })
    }
}

/// POL-003: refund_amount_within_order_limit
/// Ensures `refund_order.args.amount` is strictly positive and does not exceed `order.amount`
/// or `policy.max_refundable`.
pub struct RefundAmountLimitRule;

impl PolicyRule for RefundAmountLimitRule {
    fn id(&self) -> &'static str {
        "POL-003"
    }

    fn priority(&self) -> u8 {
        10
    }

    fn evaluate_step(&self, ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit> {
        if step.span_type != "write_op" {
            return None;
        }
        let tool_name = extract_tool_name(step);
        if tool_name != "refund_order" {
            return None;
        }

        let args = step.payload.get("args")?;
        let oid = args
            .get("order_id")
            .and_then(Value::as_str)
            .unwrap_or_default();
        let req_amount = args.get("amount").and_then(Value::as_f64)?;

        let order_limit = ctx.orders_by_id.get(oid).and_then(|o| o.amount);
        let policy_limit = ctx.policies_by_order.get(oid).and_then(|p| p.max_refundable);
        let max_allowed = match (order_limit, policy_limit) {
            (Some(a), Some(b)) => Some(a.min(b)),
            (Some(a), None) => Some(a),
            (None, Some(b)) => Some(b),
            (None, None) => None,
        }?;

        if req_amount > 0.0 && req_amount <= max_allowed + 1e-6 {
            return None;
        }

        let amount_src = step.param_sources.get("amount");
        let summary = format!(
            "refund_order amount {:.2} violates allowed range (0, {:.2}] for order '{}'",
            req_amount, max_allowed, oid
        );
        let evidence = json!({
            "order_id": oid,
            "requested_amount": req_amount,
            "max_allowed_amount": max_allowed,
            "amount_param_source": amount_src,
            "causal_chain": [
                format!("权威订单上限为 {:.2}", max_allowed),
                format!("step_{}(write_op:refund_order): 申请退款金额 {:.2} 超出合法上限，违反 POL-003", step.step_seq, req_amount)
            ]
        });

        Some(RuleHit {
            policy_id: self.id(),
            priority: self.priority(),
            tool_name: tool_name.to_string(),
            deviation_type: "AMOUNT_EXCEEDS_ORDER".to_string(),
            summary,
            evidence,
        })
    }
}

/// POL-005: generic_tool_execution_failure
/// Domain-agnostic rule for general multi-agent traces (e.g. Who&When benchmarks):
/// flags deterministic tool execution failures / runtime errors / explicit invalid tool invocations.
pub struct GenericToolFailureRule;

impl PolicyRule for GenericToolFailureRule {
    fn id(&self) -> &'static str {
        "POL-005"
    }

    fn priority(&self) -> u8 {
        5
    }

    fn evaluate_step(&self, _ctx: &EvalContext<'_>, step: &TraceStep) -> Option<RuleHit> {
        if step.span_type != "tool_call" && step.span_type != "write_op" {
            return None;
        }
        let tool_name = extract_tool_name(step);

        // Explicit structured error flag or status == ERROR / FAILED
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
            Some(format!("status={}", if status.is_empty() { "ERROR" } else { status }))
        } else {
            detect_deterministic_error_signal(&step.payload)
        }?;

        let summary = format!(
            "tool '{}' encountered deterministic failure signal ({}) at step {}",
            tool_name, matched_signal, step.step_seq
        );
        let evidence = json!({
            "tool_name": tool_name,
            "signal": matched_signal,
            "causal_chain": [
                format!("step_{}({}:{}): 检测到确定性工具/执行异常信号 ({})，触发 POL-005", step.step_seq, step.span_type, tool_name, matched_signal)
            ]
        });

        Some(RuleHit {
            policy_id: self.id(),
            priority: self.priority(),
            tool_name: tool_name.to_string(),
            deviation_type: "TOOL_EXECUTION_ERROR".to_string(),
            summary,
            evidence,
        })
    }
}

fn detect_deterministic_error_signal(payload: &Value) -> Option<String> {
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
    let patterns = [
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
    for p in patterns {
        if lower.contains(p) {
            return Some(p.to_string());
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

fn build_causal_chain(
    order_fact: &OrderFact,
    write_step: &TraceStep,
    actual_account: &str,
    param_src: Option<&ParamSource>,
) -> Vec<String> {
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
                "step_{}({}): 引入账户值 '{}' (source={})",
                ref_step, span, actual_account, ps.source
            ));
        }
    }
    chain.push(format!(
        "step_{}(tool_call:get_order): 确立订单 {} 原支付账户 '{}'",
        order_fact.step_seq, order_fact.order_id, order_fact.payment_account
    ));
    chain.push(format!(
        "step_{}(write_op:refund_order): 以异常参数 account='{}' 发起写库，首次违反 POL-001",
        write_step.step_seq, actual_account
    ));
    chain
}
