use crate::model::{AuditResult, Verdict};
use sqlx::PgPool;
use sqlx::postgres::PgPoolOptions;
use std::time::Duration;

/// Outcome of replaying and auditing one trace serially inside a concurrent worker task.
#[derive(Debug, Clone)]
pub struct ReplayOutcome {
    pub audit: AuditResult,
    pub out_of_order_steps: usize,
    pub latency_us: u64,
}

/// Async PostgreSQL persistence sink powered by `sqlx`.
#[derive(Clone)]
pub struct PostgresAuditSink {
    pool: PgPool,
}

impl PostgresAuditSink {
    pub async fn connect(database_url: &str, max_connections: u32) -> Result<Self, sqlx::Error> {
        let pool = PgPoolOptions::new()
            .max_connections(max_connections.max(4))
            .acquire_timeout(Duration::from_secs(10))
            .connect(database_url)
            .await?;
        Ok(Self { pool })
    }

    /// Asynchronously writes one replay/audit outcome into `audit_reports` and updates `traces`.
    pub async fn write_outcome(&self, outcome: &ReplayOutcome) -> Result<(), sqlx::Error> {
        let verdict_str = match outcome.audit.verdict {
            Verdict::Pass => "PASS",
            Verdict::Block => "BLOCK",
        };
        let (dev_step, policy_id, deviation_type, evidence) =
            match &outcome.audit.first_deviation {
                Some(d) => (
                    Some(d.step as i32),
                    Some(d.policy_id.as_str()),
                    Some(d.deviation_type.as_str()),
                    d.evidence.clone(),
                ),
                None => (None, None, None, serde_json::json!({})),
            };

        sqlx::query(
            r#"
            INSERT INTO audit_reports
                (trace_id, verdict, first_deviation_step, policy_id, deviation_type, out_of_order_steps, latency_us, evidence)
            VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
            "#,
        )
        .bind(&outcome.audit.trace_id)
        .bind(verdict_str)
        .bind(dev_step)
        .bind(policy_id)
        .bind(deviation_type)
        .bind(outcome.out_of_order_steps as i32)
        .bind(outcome.latency_us as i64)
        .bind(sqlx::types::Json(evidence))
        .execute(&self.pool)
        .await?;

        sqlx::query(
            r#"
            UPDATE traces
            SET verdict = $2, first_deviation_step = $3
            WHERE trace_id = $1
            "#,
        )
        .bind(&outcome.audit.trace_id)
        .bind(verdict_str)
        .bind(dev_step)
        .execute(&self.pool)
        .await?;

        Ok(())
    }

    pub async fn close(self) {
        self.pool.close().await;
    }
}
