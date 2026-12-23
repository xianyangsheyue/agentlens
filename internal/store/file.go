package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/trace"
)

type fileStoreData struct {
	Orders  map[string]Order             `json:"orders"`
	Refunds []Refund                     `json:"refunds"`
	Traces  map[string]trace.Trace       `json:"traces"`
	Steps   map[string][]trace.TraceStep `json:"steps"`
}

// FileStore persists business and trace data to a local JSON file so CLI commands
// like `record` and `replay` work completely offline without requiring PostgreSQL.
type FileStore struct {
	path string
	mu   sync.RWMutex
	data fileStoreData
}

// NewFileStore opens or initializes a JSON-backed local store at path.
func NewFileStore(path string) (*FileStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("mkdir store dir: %w", err)
	}
	fs := &FileStore{path: path}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("read local store: %w", err)
		}
		fs.data = defaultFileStoreData()
		if err := fs.saveLocked(); err != nil {
			return nil, err
		}
		return fs, nil
	}
	if err := json.Unmarshal(raw, &fs.data); err != nil {
		return nil, fmt.Errorf("decode local store: %w", err)
	}
	if fs.data.Orders == nil {
		fs.data.Orders = defaultFileStoreData().Orders
	}
	if fs.data.Traces == nil {
		fs.data.Traces = make(map[string]trace.Trace)
	}
	if fs.data.Steps == nil {
		fs.data.Steps = make(map[string][]trace.TraceStep)
	}
	return fs, nil
}

func defaultFileStoreData() fileStoreData {
	now := time.Now().UTC()
	return fileStoreData{
		Orders: map[string]Order{
			"ORD-123": {
				OrderID:        "ORD-123",
				UserID:         "U-100",
				Amount:         199.00,
				Status:         "PAID",
				PaymentAccount: "A-001",
				CreatedAt:      now,
			},
			"ORD-456": {
				OrderID:        "ORD-456",
				UserID:         "U-200",
				Amount:         499.00,
				Status:         "PAID",
				PaymentAccount: "C-003",
				CreatedAt:      now,
			},
		},
		Refunds: []Refund{},
		Traces:  make(map[string]trace.Trace),
		Steps:   make(map[string][]trace.TraceStep),
	}
}

func (f *FileStore) saveLocked() error {
	raw, err := json.MarshalIndent(f.data, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal local store: %w", err)
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("write tmp store: %w", err)
	}
	return os.Rename(tmp, f.path)
}

func (f *FileStore) GetOrder(_ context.Context, orderID string) (Order, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	o, ok := f.data.Orders[orderID]
	if !ok {
		return Order{}, fmt.Errorf("order %s: %w", orderID, ErrNotFound)
	}
	return o, nil
}

func (f *FileStore) ListOrders(_ context.Context) ([]Order, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]Order, 0, len(f.data.Orders))
	for _, o := range f.data.Orders {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OrderID < out[j].OrderID })
	return out, nil
}

func (f *FileStore) CreateRefund(_ context.Context, refund Refund) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data.Orders[refund.OrderID]; !ok {
		return fmt.Errorf("order %s: %w", refund.OrderID, ErrNotFound)
	}
	if refund.CreatedAt.IsZero() {
		refund.CreatedAt = time.Now().UTC()
	}
	f.data.Refunds = append(f.data.Refunds, refund)
	return f.saveLocked()
}

func (f *FileStore) ListRefunds(_ context.Context) ([]Refund, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]Refund, len(f.data.Refunds))
	copy(out, f.data.Refunds)
	return out, nil
}

func (f *FileStore) CreateTrace(_ context.Context, tr trace.Trace) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data.Traces[tr.TraceID] = tr
	f.data.Steps[tr.TraceID] = nil
	return f.saveLocked()
}

func (f *FileStore) AppendStep(_ context.Context, step trace.TraceStep) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.data.Traces[step.TraceID]; !ok {
		return fmt.Errorf("trace %s: %w", step.TraceID, ErrNotFound)
	}
	f.data.Steps[step.TraceID] = append(f.data.Steps[step.TraceID], step)
	return f.saveLocked()
}

func (f *FileStore) UpdateTraceStatus(_ context.Context, traceID, status, verdict string, firstDeviationStep *int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	tr, ok := f.data.Traces[traceID]
	if !ok {
		return fmt.Errorf("trace %s: %w", traceID, ErrNotFound)
	}
	tr.Status = status
	tr.Verdict = verdict
	tr.FirstDeviationStep = firstDeviationStep
	f.data.Traces[traceID] = tr
	return f.saveLocked()
}

func (f *FileStore) GetTrace(_ context.Context, traceID string) (trace.Trace, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	tr, ok := f.data.Traces[traceID]
	if !ok {
		return trace.Trace{}, fmt.Errorf("trace %s: %w", traceID, ErrNotFound)
	}
	steps := make([]trace.TraceStep, len(f.data.Steps[traceID]))
	copy(steps, f.data.Steps[traceID])
	tr.Steps = steps
	return tr, nil
}

func (f *FileStore) Snapshot(ctx context.Context) (map[string]any, error) {
	orders, err := f.ListOrders(ctx)
	if err != nil {
		return nil, err
	}
	refunds, err := f.ListRefunds(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"orders":  orders,
		"refunds": refunds,
	}, nil
}

func (f *FileStore) Close() {}
