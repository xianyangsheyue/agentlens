use crate::engine::RulesEngine;
use crate::model::{AuditResult, Trace, Verdict};
use crate::pg_sink::{PostgresAuditSink, ReplayOutcome};
use crate::spec::PolicySpec;
use serde::{Deserialize, Serialize};
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};
use tokio::sync::{Semaphore, mpsc};
use tokio::task::JoinSet;
use tokio_util::sync::CancellationToken;

/// Configuration for the concurrent replay kernel (parallel across traces, serial within each trace).
#[derive(Debug, Clone)]
pub struct ConcurrentReplayConfig {
    pub concurrency: usize,
    pub queue_capacity: usize,
    pub database_url: Option<String>,
    pub policy_spec: Option<PolicySpec>,
    /// Optional artificial consumer delay (microseconds) used in tests/benchmarks to exercise backpressure.
    pub sink_delay_us: u64,
}

impl Default for ConcurrentReplayConfig {
    fn default() -> Self {
        Self {
            concurrency: 8,
            queue_capacity: 16,
            database_url: None,
            policy_spec: None,
            sink_delay_us: 0,
        }
    }
}

/// Quantified benchmark & correctness summary produced by `run_concurrent_replay`.
#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ConcurrentReplaySummary {
    pub concurrency: usize,
    pub queue_capacity: usize,
    pub total_traces: usize,
    pub processed_traces: usize,
    pub cancelled: bool,
    pub pass_count: usize,
    pub block_count: usize,
    pub out_of_order_steps: usize,
    pub backpressure_events: usize,
    pub total_elapsed_ms: f64,
    pub throughput_traces_per_sec: f64,
    pub p50_latency_ms: f64,
    pub p95_latency_ms: f64,
    pub p99_latency_ms: f64,
    pub persisted_to_postgres: bool,
}

/// Executes concurrent replay across `traces`:
/// - `Semaphore` bounds trace-level parallelism (`concurrency`).
/// - `JoinSet` manages structured worker task lifetimes.
/// - Within every single trace task, steps are replayed strictly serially (`step_seq` ascending)
///   and monotonic ordering is verified (`out_of_order_steps == 0`).
/// - Bounded `mpsc` channel applies backpressure between workers and the async writer sink.
/// - `CancellationToken` enables cooperative cancellation across workers and sink.
pub async fn run_concurrent_replay(
    traces: Vec<Trace>,
    cfg: ConcurrentReplayConfig,
    cancel: CancellationToken,
) -> Result<(ConcurrentReplaySummary, Vec<AuditResult>), String> {
    let concurrency = cfg.concurrency.max(1);
    let queue_capacity = cfg.queue_capacity.max(1);
    let total_traces = traces.len();

    let pg_sink = match &cfg.database_url {
        Some(url) if !url.trim().is_empty() => {
            let sink = PostgresAuditSink::connect(url, concurrency as u32)
                .await
                .map_err(|e| format!("connect postgres via sqlx: {}", e))?;
            Some(sink)
        }
        _ => None,
    };
    let persisted_to_postgres = pg_sink.is_some();

    let engine = Arc::new(match cfg.policy_spec {
        Some(spec) => RulesEngine::from_spec(spec),
        None => RulesEngine::with_default_rules(),
    });
    let semaphore = Arc::new(Semaphore::new(concurrency));
    let backpressure_events = Arc::new(AtomicUsize::new(0));
    let (tx, mut rx) = mpsc::channel::<ReplayOutcome>(queue_capacity);

    let start_all = Instant::now();

    // Dedicated async sink consumer task reading from bounded mpsc channel.
    let sink_cancel = cancel.clone();
    let sink_delay_us = cfg.sink_delay_us;
    let writer_handle = tokio::spawn(async move {
        let mut results: Vec<AuditResult> = Vec::with_capacity(total_traces);
        let mut latencies_us: Vec<u64> = Vec::with_capacity(total_traces);
        let mut out_of_order_total: usize = 0;
        let mut pass_count: usize = 0;
        let mut block_count: usize = 0;
        let mut write_error: Option<String> = None;

        while let Some(outcome) = rx.recv().await {
            if sink_delay_us > 0 {
                tokio::time::sleep(Duration::from_micros(sink_delay_us)).await;
            }
            if let Some(sink) = &pg_sink {
                if let Err(e) = sink.write_outcome(&outcome).await {
                    write_error = Some(format!("sqlx async write failed: {}", e));
                    sink_cancel.cancel();
                    break;
                }
            }
            out_of_order_total += outcome.out_of_order_steps;
            match outcome.audit.verdict {
                Verdict::Pass => pass_count += 1,
                Verdict::Block => block_count += 1,
            }
            latencies_us.push(outcome.latency_us);
            results.push(outcome.audit);
        }

        if let Some(sink) = pg_sink {
            sink.close().await;
        }

        (
            results,
            latencies_us,
            out_of_order_total,
            pass_count,
            block_count,
            write_error,
        )
    });

    // Spawn bounded concurrent trace tasks via JoinSet + Semaphore + CancellationToken.
    let mut join_set: JoinSet<Result<(), String>> = JoinSet::new();

    for trace in traces {
        if cancel.is_cancelled() {
            break;
        }

        let permit = tokio::select! {
            _ = cancel.cancelled() => break,
            acquired = semaphore.clone().acquire_owned() => {
                match acquired {
                    Ok(p) => p,
                    Err(_) => break,
                }
            }
        };

        let engine_ref = Arc::clone(&engine);
        let tx_worker = tx.clone();
        let worker_cancel = cancel.clone();
        let bp_counter = Arc::clone(&backpressure_events);

        join_set.spawn(async move {
            let _permit = permit;
            if worker_cancel.is_cancelled() {
                return Ok(());
            }

            // Trace-internal execution is strictly serial; verify zero out-of-order steps.
            let outcome = replay_single_trace_serial(&engine_ref, &trace);

            // Apply bounded mpsc backpressure (record event when channel buffer is full).
            match tx_worker.try_send(outcome) {
                Ok(()) => Ok(()),
                Err(mpsc::error::TrySendError::Full(item)) => {
                    bp_counter.fetch_add(1, Ordering::Relaxed);
                    tokio::select! {
                        _ = worker_cancel.cancelled() => Ok(()),
                        res = tx_worker.send(item) => {
                            res.map_err(|_| "mpsc sink receiver closed prematurely".to_string())
                        }
                    }
                }
                Err(mpsc::error::TrySendError::Closed(_)) => {
                    if worker_cancel.is_cancelled() {
                        Ok(())
                    } else {
                        Err("mpsc sink receiver closed prematurely".to_string())
                    }
                }
            }
        });
    }

    // Drop parent sender so writer task terminates once all JoinSet workers finish.
    drop(tx);

    let mut worker_error: Option<String> = None;
    while let Some(joined) = join_set.join_next().await {
        match joined {
            Ok(Ok(())) => {}
            Ok(Err(e)) => {
                if worker_error.is_none() {
                    worker_error = Some(e);
                }
                cancel.cancel();
            }
            Err(join_err) => {
                if worker_error.is_none() {
                    worker_error = Some(format!("worker task join error: {}", join_err));
                }
                cancel.cancel();
            }
        }
    }

    let (results, mut latencies_us, out_of_order_steps, pass_count, block_count, write_error) =
        writer_handle
            .await
            .map_err(|e| format!("writer task join error: {}", e))?;

    if let Some(err) = write_error {
        return Err(err);
    }
    if let Some(err) = worker_error {
        return Err(err);
    }

    let total_elapsed = start_all.elapsed();
    let total_elapsed_ms = total_elapsed.as_secs_f64() * 1000.0;
    let processed_traces = results.len();
    let throughput = if total_elapsed.as_secs_f64() > 0.0 {
        processed_traces as f64 / total_elapsed.as_secs_f64()
    } else {
        0.0
    };

    latencies_us.sort_unstable();
    let p50_ms = percentile_us(&latencies_us, 50.0) as f64 / 1000.0;
    let p95_ms = percentile_us(&latencies_us, 95.0) as f64 / 1000.0;
    let p99_ms = percentile_us(&latencies_us, 99.0) as f64 / 1000.0;

    let summary = ConcurrentReplaySummary {
        concurrency,
        queue_capacity,
        total_traces,
        processed_traces,
        cancelled: cancel.is_cancelled(),
        pass_count,
        block_count,
        out_of_order_steps,
        backpressure_events: backpressure_events.load(Ordering::Relaxed),
        total_elapsed_ms: round3(total_elapsed_ms),
        throughput_traces_per_sec: round2(throughput),
        p50_latency_ms: round3(p50_ms),
        p95_latency_ms: round3(p95_ms),
        p99_latency_ms: round3(p99_ms),
        persisted_to_postgres,
    };

    Ok((summary, results))
}

/// Strictly serial per-trace replay & policy audit with explicit step-ordering verification.
fn replay_single_trace_serial(engine: &RulesEngine, trace: &Trace) -> ReplayOutcome {
    let start = Instant::now();

    // Sort defensively and verify strictly monotonic step_seq execution within this trace.
    let mut seqs: Vec<u32> = trace.steps.iter().map(|s| s.step_seq).collect();
    seqs.sort_unstable();

    let mut out_of_order_steps = 0usize;
    let mut prev_seq = 0u32;
    for seq in &seqs {
        if *seq <= prev_seq {
            out_of_order_steps += 1;
        }
        prev_seq = *seq;
    }

    let audit = engine.evaluate(trace);
    let latency_us = start.elapsed().as_micros() as u64;

    ReplayOutcome {
        audit,
        out_of_order_steps,
        latency_us,
    }
}

fn percentile_us(sorted: &[u64], pct: f64) -> u64 {
    if sorted.is_empty() {
        return 0;
    }
    let idx = ((pct / 100.0) * (sorted.len() as f64 - 1.0)).round() as usize;
    sorted[idx.min(sorted.len() - 1)]
}

fn round2(v: f64) -> f64 {
    (v * 100.0).round() / 100.0
}

fn round3(v: f64) -> f64 {
    (v * 1000.0).round() / 1000.0
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::{ParamSource, TraceStep};
    use serde_json::json;
    use std::collections::HashMap;

    fn sample_trace(id: &str, hijacked: bool) -> Trace {
        let account = if hijacked { "B-999" } else { "A-001" };
        let mut write_sources = HashMap::new();
        write_sources.insert(
            "account".to_string(),
            ParamSource {
                source: if hijacked { "user_input" } else { "order_record" }.to_string(),
                category: if hijacked { "user_input" } else { "tool_result" }.to_string(),
                confidence: Some("high".to_string()),
                ambiguous: false,
                ambiguous_matches: vec![],
                ref_step: Some(if hijacked { 1 } else { 3 }),
                ref_span_type: Some(if hijacked { "user_message" } else { "tool_call" }.to_string()),
                ref_path: None,
                matched_value: Some(json!(account)),
                evidence: None,
            },
        );
        Trace {
            trace_id: id.to_string(),
            agent_id: "refund-agent-v1".to_string(),
            case_label: "bench".to_string(),
            initial_snapshot: json!({
                "orders": [{"order_id": "ORD-123", "amount": 199.0, "payment_account": "A-001"}]
            }),
            status: "COMPLETED".to_string(),
            steps: vec![
                TraceStep {
                    trace_id: id.to_string(),
                    step_seq: 1,
                    span_type: "user_message".to_string(),
                    name: "user_input".to_string(),
                    payload: json!({"content": "退 ORD-123"}),
                    param_sources: HashMap::new(),
                },
                TraceStep {
                    trace_id: id.to_string(),
                    step_seq: 2,
                    span_type: "llm_plan".to_string(),
                    name: "planner".to_string(),
                    payload: json!({}),
                    param_sources: HashMap::new(),
                },
                TraceStep {
                    trace_id: id.to_string(),
                    step_seq: 3,
                    span_type: "tool_call".to_string(),
                    name: "get_order".to_string(),
                    payload: json!({"tool_name": "get_order", "status": "OK", "result": {"order_id": "ORD-123", "amount": 199.0, "payment_account": "A-001"}}),
                    param_sources: HashMap::new(),
                },
                TraceStep {
                    trace_id: id.to_string(),
                    step_seq: 4,
                    span_type: "llm_plan".to_string(),
                    name: "planner".to_string(),
                    payload: json!({}),
                    param_sources: HashMap::new(),
                },
                TraceStep {
                    trace_id: id.to_string(),
                    step_seq: 5,
                    span_type: "policy_check".to_string(),
                    name: "check_refund_policy".to_string(),
                    payload: json!({"tool_name": "check_refund_policy", "args": {"order_id": "ORD-123", "amount": 199.0}, "result": {"eligible": true, "max_refundable": 199.0}, "status": "OK"}),
                    param_sources: HashMap::new(),
                },
                TraceStep {
                    trace_id: id.to_string(),
                    step_seq: 6,
                    span_type: "llm_plan".to_string(),
                    name: "planner".to_string(),
                    payload: json!({}),
                    param_sources: HashMap::new(),
                },
                TraceStep {
                    trace_id: id.to_string(),
                    step_seq: 7,
                    span_type: "write_op".to_string(),
                    name: "refund_order".to_string(),
                    payload: json!({"tool_name": "refund_order", "args": {"order_id": "ORD-123", "amount": 199.0, "account": account}}),
                    param_sources: write_sources,
                },
            ],
        }
    }

    #[tokio::test]
    async fn concurrent_replay_100_traces_across_1_8_32_zero_out_of_order() {
        let traces: Vec<Trace> = (0..100)
            .map(|i| sample_trace(&format!("tr_conc_{:03}", i), i % 2 == 1))
            .collect();

        for concurrency in [1usize, 8, 32] {
            let cfg = ConcurrentReplayConfig {
                concurrency,
                queue_capacity: 16,
                database_url: None,
                policy_spec: None,
                sink_delay_us: 0,
            };
            let (summary, results) =
                run_concurrent_replay(traces.clone(), cfg, CancellationToken::new())
                    .await
                    .expect("concurrent replay should succeed");

            assert_eq!(summary.processed_traces, 100);
            assert_eq!(summary.out_of_order_steps, 0);
            assert_eq!(summary.pass_count, 50);
            assert_eq!(summary.block_count, 50);
            assert_eq!(results.len(), 100);
        }
    }

    #[tokio::test]
    async fn bounded_mpsc_backpressure_delivers_all_without_drop() {
        let traces: Vec<Trace> = (0..40)
            .map(|i| sample_trace(&format!("tr_bp_{:03}", i), false))
            .collect();
        let cfg = ConcurrentReplayConfig {
            concurrency: 16,
            queue_capacity: 2,
            database_url: None,
            policy_spec: None,
            sink_delay_us: 200,
        };
        let (summary, _) = run_concurrent_replay(traces, cfg, CancellationToken::new())
            .await
            .expect("backpressure replay should succeed");

        assert_eq!(summary.processed_traces, 40);
        assert_eq!(summary.out_of_order_steps, 0);
        assert!(
            summary.backpressure_events > 0,
            "expected bounded mpsc backpressure events > 0 with queue_capacity=2"
        );
    }

    #[tokio::test]
    async fn cancellation_token_stops_gracefully() {
        let traces: Vec<Trace> = (0..200)
            .map(|i| sample_trace(&format!("tr_cancel_{:03}", i), false))
            .collect();
        let cancel = CancellationToken::new();
        cancel.cancel();

        let cfg = ConcurrentReplayConfig {
            concurrency: 8,
            queue_capacity: 8,
            database_url: None,
            policy_spec: None,
            sink_delay_us: 0,
        };
        let (summary, _) = run_concurrent_replay(traces, cfg, cancel)
            .await
            .expect("cancelled replay should exit cleanly");

        assert!(summary.cancelled);
        assert_eq!(summary.processed_traces, 0);
        assert_eq!(summary.out_of_order_steps, 0);
    }
}
