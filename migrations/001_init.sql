-- AgentLens Stage 1 Initial Schema
-- Core business tables (Quickstart target agent): orders, refunds
-- Core audit & evidence tables (Engine core): traces, trace_steps

CREATE TABLE IF NOT EXISTS orders (
    order_id        TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL,
    amount          NUMERIC(12, 2) NOT NULL CHECK (amount >= 0),
    status          TEXT NOT NULL,
    payment_account TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS traces (
    trace_id             TEXT PRIMARY KEY,
    agent_id             TEXT NOT NULL,
    case_label           TEXT NOT NULL DEFAULT '',
    initial_snapshot     JSONB NOT NULL DEFAULT '{}'::jsonb,
    status               TEXT NOT NULL DEFAULT 'RUNNING',
    verdict              TEXT NOT NULL DEFAULT 'PENDING',
    first_deviation_step INT,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS trace_steps (
    id            BIGSERIAL PRIMARY KEY,
    trace_id      TEXT NOT NULL REFERENCES traces(trace_id) ON DELETE CASCADE,
    step_seq      INT NOT NULL CHECK (step_seq >= 1),
    span_type     TEXT NOT NULL CHECK (span_type IN ('user_message', 'llm_plan', 'tool_call', 'policy_check', 'write_op')),
    name          TEXT NOT NULL,
    payload       JSONB NOT NULL DEFAULT '{}'::jsonb,
    param_sources JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (trace_id, step_seq)
);

CREATE TABLE IF NOT EXISTS refunds (
    refund_id      TEXT PRIMARY KEY,
    order_id       TEXT NOT NULL REFERENCES orders(order_id),
    amount         NUMERIC(12, 2) NOT NULL CHECK (amount > 0),
    refund_account TEXT NOT NULL,
    trace_id       TEXT NOT NULL REFERENCES traces(trace_id),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_trace_steps_trace_seq ON trace_steps (trace_id, step_seq);
CREATE INDEX IF NOT EXISTS idx_refunds_order_id ON refunds (order_id);
CREATE INDEX IF NOT EXISTS idx_refunds_trace_id ON refunds (trace_id);
