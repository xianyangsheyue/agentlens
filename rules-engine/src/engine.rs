use crate::model::{AuditResult, FirstDeviation, Trace, Verdict, Violation};
use crate::policy::{
    EvalContext, GenericToolFailureRule, PolicyCheckRequiredRule, PolicyRule, RefundAccountRule,
    RefundAmountLimitRule, RuleHit, ToolSnapshotIntegrityRule,
};

/// Deterministic audit rules evaluator locating the earliest policy deviation in a trace.
pub struct RulesEngine {
    rules: Vec<Box<dyn PolicyRule>>,
}

impl Default for RulesEngine {
    fn default() -> Self {
        Self::with_default_rules()
    }
}

impl RulesEngine {
    pub fn new(rules: Vec<Box<dyn PolicyRule>>) -> Self {
        Self { rules }
    }

    /// Registers POL-004, POL-002, POL-001, POL-003, and generic POL-005.
    pub fn with_default_rules() -> Self {
        Self::new(vec![
            Box::new(ToolSnapshotIntegrityRule),
            Box::new(PolicyCheckRequiredRule),
            Box::new(RefundAccountRule),
            Box::new(RefundAmountLimitRule),
            Box::new(GenericToolFailureRule),
        ])
    }

    /// Evaluates steps strictly in `step_seq` ascending order and returns a deterministic AuditResult.
    pub fn evaluate(&self, trace: &Trace) -> AuditResult {
        let mut ordered: Vec<_> = trace.steps.iter().collect();
        ordered.sort_by_key(|s| s.step_seq);

        let mut ctx = EvalContext::new(trace);
        let mut first_deviation: Option<FirstDeviation> = None;
        let mut violations: Vec<Violation> = Vec::new();

        for step in &ordered {
            let mut step_hits: Vec<RuleHit> = self
                .rules
                .iter()
                .filter_map(|rule| rule.evaluate_step(&ctx, step))
                .collect();

            // Highest priority rule comes first when multiple rules fire on the same step.
            step_hits.sort_by(|a, b| b.priority.cmp(&a.priority));

            for hit in &step_hits {
                violations.push(Violation {
                    step: step.step_seq,
                    policy_id: hit.policy_id.to_string(),
                    deviation_type: hit.deviation_type.clone(),
                    summary: hit.summary.clone(),
                });
            }

            if first_deviation.is_none() {
                if let Some(primary) = step_hits.into_iter().next() {
                    first_deviation = Some(FirstDeviation {
                        step: step.step_seq,
                        span_type: step.span_type.clone(),
                        tool_name: primary.tool_name,
                        policy_id: primary.policy_id.to_string(),
                        deviation_type: primary.deviation_type,
                        summary: primary.summary,
                        evidence: primary.evidence,
                    });
                }
            }

            ctx.observe(step);
        }

        let verdict = if first_deviation.is_some() {
            Verdict::Block
        } else {
            Verdict::Pass
        };

        AuditResult {
            trace_id: trace.trace_id.clone(),
            verdict,
            evaluated_steps: ordered.len(),
            first_deviation,
            violations,
        }
    }

    pub fn evaluate_batch(&self, traces: &[Trace]) -> Vec<AuditResult> {
        traces.iter().map(|t| self.evaluate(t)).collect()
    }
}
