use crate::model::{AuditResult, FirstDeviation, Trace, Verdict, Violation};
use crate::policy::{EvalContext, PolicyRule, RuleHit, compile_rule};
use crate::spec::PolicySpec;

/// Deterministic audit rules evaluator locating the earliest policy deviation in a trace.
pub struct RulesEngine {
    spec_name: String,
    rules: Vec<Box<dyn PolicyRule>>,
}

impl Default for RulesEngine {
    fn default() -> Self {
        Self::with_default_rules()
    }
}

impl RulesEngine {
    pub fn new(spec_name: impl Into<String>, rules: Vec<Box<dyn PolicyRule>>) -> Self {
        Self {
            spec_name: spec_name.into(),
            rules,
        }
    }

    /// Compiles a data-driven `PolicySpec` into an executable RulesEngine.
    pub fn from_spec(spec: PolicySpec) -> Self {
        let name = spec.name;
        let rules = spec.rules.into_iter().map(compile_rule).collect();
        Self::new(name, rules)
    }

    /// Loads the built-in quickstart refund policy spec (equivalent to `policies/refund.json`).
    pub fn with_default_rules() -> Self {
        Self::from_spec(PolicySpec::default_refund_spec())
    }

    pub fn spec_name(&self) -> &str {
        &self.spec_name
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
                    policy_id: hit.policy_id.clone(),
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
                        policy_id: primary.policy_id,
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
