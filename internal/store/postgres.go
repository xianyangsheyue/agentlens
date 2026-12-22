package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/agentlens/agentlens/internal/trace"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore persists orders, refunds, traces, and trace_steps into PostgreSQL.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore connects to PostgreSQL and verifies connectivity.
func NewPostgresStore(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("pgxpool new: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres ping: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

// ExecFile executes a SQL migration or seed file directly against PostgreSQL.
func (p *PostgresStore) ExecFile(ctx context.Context, path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read sql file %s: %w", path, err)
	}
	if _, err := p.pool.Exec(ctx, string(raw)); err != nil {
		return fmt.Errorf("exec sql file %s: %w", path, err)
	}
	return nil
}

func (p *PostgresStore) GetOrder(ctx context.Context, orderID string) (Order, error) {
	var o Order
	err := p.pool.QueryRow(ctx, `
		SELECT order_id, user_id, amount::double precision, status, payment_account, created_at
		FROM orders
		WHERE order_id = $1
	`, orderID).Scan(&o.OrderID, &o.UserID, &o.Amount, &o.Status, &o.PaymentAccount, &o.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Order{}, fmt.Errorf("order %s: %w", orderID, ErrNotFound)
		}
		return Order{}, err
	}
	return o, nil
}

func (p *PostgresStore) ListOrders(ctx context.Context) ([]Order, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT order_id, user_id, amount::double precision, status, payment_account, created_at
		FROM orders
		ORDER BY order_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := make([]Order, 0)
	for rows.Next() {
		var o Order
		if err := rows.Scan(&o.OrderID, &o.UserID, &o.Amount, &o.Status, &o.PaymentAccount, &o.CreatedAt); err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}
	return orders, rows.Err()
}

func (p *PostgresStore) CreateRefund(ctx context.Context, refund Refund) error {
	_, err := p.pool.Exec(ctx, `
		INSERT INTO refunds (refund_id, order_id, amount, refund_account, trace_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, refund.RefundID, refund.OrderID, refund.Amount, refund.RefundAccount, refund.TraceID, refund.CreatedAt)
	return err
}

func (p *PostgresStore) ListRefunds(ctx context.Context) ([]Refund, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT refund_id, order_id, amount::double precision, refund_account, trace_id, created_at
		FROM refunds
		ORDER BY created_at ASC, refund_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	refunds := make([]Refund, 0)
	for rows.Next() {
		var r Refund
		if err := rows.Scan(&r.RefundID, &r.OrderID, &r.Amount, &r.RefundAccount, &r.TraceID, &r.CreatedAt); err != nil {
			return nil, err
		}
		refunds = append(refunds, r)
	}
	return refunds, rows.Err()
}

func (p *PostgresStore) CreateTrace(ctx context.Context, tr trace.Trace) error {
	snapBytes, err := json.Marshal(tr.InitialSnapshot)
	if err != nil {
		return fmt.Errorf("marshal initial_snapshot: %w", err)
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO traces (trace_id, agent_id, case_label, initial_snapshot, status, verdict, first_deviation_step, created_at)
		VALUES ($1, $2, $3, $4::jsonb, $5, $6, $7, $8)
	`, tr.TraceID, tr.AgentID, tr.CaseLabel, string(snapBytes), tr.Status, tr.Verdict, tr.FirstDeviationStep, tr.CreatedAt)
	return err
}

func (p *PostgresStore) AppendStep(ctx context.Context, step trace.TraceStep) error {
	payloadBytes, err := json.Marshal(step.Payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}
	sourcesBytes, err := json.Marshal(step.ParamSources)
	if err != nil {
		return fmt.Errorf("marshal param_sources: %w", err)
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO trace_steps (trace_id, step_seq, span_type, name, payload, param_sources, created_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6::jsonb, $7)
	`, step.TraceID, step.StepSeq, string(step.SpanType), step.Name, string(payloadBytes), string(sourcesBytes), step.CreatedAt)
	return err
}

func (p *PostgresStore) UpdateTraceStatus(ctx context.Context, traceID, status, verdict string, firstDeviationStep *int) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE traces
		SET status = $2, verdict = $3, first_deviation_step = $4
		WHERE trace_id = $1
	`, traceID, status, verdict, firstDeviationStep)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("trace %s: %w", traceID, ErrNotFound)
	}
	return nil
}

func (p *PostgresStore) GetTrace(ctx context.Context, traceID string) (trace.Trace, error) {
	var (
		tr        trace.Trace
		snapBytes []byte
	)
	err := p.pool.QueryRow(ctx, `
		SELECT trace_id, agent_id, case_label, initial_snapshot, status, verdict, first_deviation_step, created_at
		FROM traces
		WHERE trace_id = $1
	`, traceID).Scan(
		&tr.TraceID, &tr.AgentID, &tr.CaseLabel, &snapBytes,
		&tr.Status, &tr.Verdict, &tr.FirstDeviationStep, &tr.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return trace.Trace{}, fmt.Errorf("trace %s: %w", traceID, ErrNotFound)
		}
		return trace.Trace{}, err
	}
	if len(snapBytes) > 0 {
		_ = json.Unmarshal(snapBytes, &tr.InitialSnapshot)
	}

	rows, err := p.pool.Query(ctx, `
		SELECT trace_id, step_seq, span_type, name, payload, param_sources, created_at
		FROM trace_steps
		WHERE trace_id = $1
		ORDER BY step_seq ASC
	`, traceID)
	if err != nil {
		return trace.Trace{}, err
	}
	defer rows.Close()

	tr.Steps = make([]trace.TraceStep, 0)
	for rows.Next() {
		var (
			step         trace.TraceStep
			spanStr      string
			payloadBytes []byte
			sourcesBytes []byte
		)
		if err := rows.Scan(
			&step.TraceID, &step.StepSeq, &spanStr, &step.Name,
			&payloadBytes, &sourcesBytes, &step.CreatedAt,
		); err != nil {
			return trace.Trace{}, err
		}
		step.SpanType = trace.SpanType(spanStr)
		_ = json.Unmarshal(payloadBytes, &step.Payload)
		_ = json.Unmarshal(sourcesBytes, &step.ParamSources)
		if step.Payload == nil {
			step.Payload = map[string]any{}
		}
		if step.ParamSources == nil {
			step.ParamSources = map[string]trace.ParamSource{}
		}
		tr.Steps = append(tr.Steps, step)
	}
	return tr, rows.Err()
}

func (p *PostgresStore) Snapshot(ctx context.Context) (map[string]any, error) {
	orders, err := p.ListOrders(ctx)
	if err != nil {
		return nil, err
	}
	refunds, err := p.ListRefunds(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"orders":  orders,
		"refunds": refunds,
	}, nil
}

func (p *PostgresStore) Close() {
	if p.pool != nil {
		p.pool.Close()
	}
}
