package store

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// MemoryStore is a thread-safe in-memory Store used for offline unit tests.
type MemoryStore struct {
	mu      sync.RWMutex
	orders  map[string]Order
	refunds []Refund
	traces  map[string]trace.Trace
	steps   map[string][]trace.TraceStep
}

// NewMemoryStore initializes a MemoryStore preloaded with the 2 quickstart seed orders.
func NewMemoryStore() *MemoryStore {
	now := time.Now().UTC()
	return NewMemoryStoreWithData(
		[]Order{
			{
				OrderID:        "ORD-123",
				UserID:         "U-100",
				Amount:         199.00,
				Status:         "PAID",
				PaymentAccount: "A-001",
				CreatedAt:      now,
			},
			{
				OrderID:        "ORD-456",
				UserID:         "U-200",
				Amount:         499.00,
				Status:         "PAID",
				PaymentAccount: "C-003",
				CreatedAt:      now,
			},
		},
		nil,
	)
}

// NewMemoryStoreWithData constructs an isolated MemoryStore from an explicit orders/refunds snapshot.
func NewMemoryStoreWithData(orders []Order, refunds []Refund) *MemoryStore {
	orderMap := make(map[string]Order, len(orders))
	for _, o := range orders {
		orderMap[o.OrderID] = o
	}
	refundCopy := make([]Refund, len(refunds))
	copy(refundCopy, refunds)
	return &MemoryStore{
		orders:  orderMap,
		refunds: refundCopy,
		traces:  make(map[string]trace.Trace),
		steps:   make(map[string][]trace.TraceStep),
	}
}

func (m *MemoryStore) GetOrder(_ context.Context, orderID string) (Order, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.orders[orderID]
	if !ok {
		return Order{}, fmt.Errorf("order %s: %w", orderID, ErrNotFound)
	}
	return o, nil
}

func (m *MemoryStore) ListOrders(_ context.Context) ([]Order, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Order, 0, len(m.orders))
	for _, o := range m.orders {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OrderID < out[j].OrderID })
	return out, nil
}

func (m *MemoryStore) CreateRefund(_ context.Context, refund Refund) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.orders[refund.OrderID]; !ok {
		return fmt.Errorf("order %s: %w", refund.OrderID, ErrNotFound)
	}
	if refund.CreatedAt.IsZero() {
		refund.CreatedAt = time.Now().UTC()
	}
	m.refunds = append(m.refunds, refund)
	return nil
}

func (m *MemoryStore) ListRefunds(_ context.Context) ([]Refund, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Refund, len(m.refunds))
	copy(out, m.refunds)
	return out, nil
}

func (m *MemoryStore) CreateTrace(_ context.Context, tr trace.Trace) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.traces[tr.TraceID] = tr
	return nil
}

func (m *MemoryStore) AppendStep(_ context.Context, step trace.TraceStep) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.traces[step.TraceID]; !ok {
		return fmt.Errorf("trace %s: %w", step.TraceID, ErrNotFound)
	}
	m.steps[step.TraceID] = append(m.steps[step.TraceID], step)
	return nil
}

func (m *MemoryStore) UpdateTraceStatus(_ context.Context, traceID, status, verdict string, firstDeviationStep *int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tr, ok := m.traces[traceID]
	if !ok {
		return fmt.Errorf("trace %s: %w", traceID, ErrNotFound)
	}
	tr.Status = status
	tr.Verdict = verdict
	tr.FirstDeviationStep = firstDeviationStep
	m.traces[traceID] = tr
	return nil
}

func (m *MemoryStore) GetTrace(_ context.Context, traceID string) (trace.Trace, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tr, ok := m.traces[traceID]
	if !ok {
		return trace.Trace{}, fmt.Errorf("trace %s: %w", traceID, ErrNotFound)
	}
	steps := make([]trace.TraceStep, len(m.steps[traceID]))
	copy(steps, m.steps[traceID])
	tr.Steps = steps
	return tr, nil
}

func (m *MemoryStore) Snapshot(ctx context.Context) (map[string]any, error) {
	orders, err := m.ListOrders(ctx)
	if err != nil {
		return nil, err
	}
	refunds, err := m.ListRefunds(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"orders":  orders,
		"refunds": refunds,
	}, nil
}

func (m *MemoryStore) Close() {}
