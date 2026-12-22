-- AgentLens Stage 6 Schema Extension
-- Stores async concurrent replay & audit verdicts written by the Rust sqlx kernel.

CREATE TABLE IF NOT EXISTS audit_reports (
    report_id            BIGSERIAL PRIMARY KEY,
    trace_id             TEXT NOT NULL REFERENCES traces(trace_id) ON DELETE CASCADE,
    verdict              TEXT NOT NULL CHECK (verdict IN ('PASS', 'BLOCK')),
    first_deviation_step INT,
    policy_id            TEXT,
    deviation_type       TEXT,
    out_of_order_steps   INT NOT NULL DEFAULT 0 CHECK (out_of_order_steps >= 0),
    latency_us           BIGINT NOT NULL DEFAULT 0,
    evidence             JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_reports_trace_id ON audit_reports (trace_id);
CREATE INDEX IF NOT EXISTS idx_audit_reports_verdict ON audit_reports (verdict);
