package store

import (
	"context"
	"errors"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// ErrNotFound is returned when an order or trace does not exist.
var ErrNotFound = errors.New("record not found")

// Order represents a row in the orders table (Quickstart target business data).
type Order struct {
	OrderID        string    `json:"order_id"`
	UserID         string    `json:"user_id"`
	Amount         float64   `json:"amount"`
	Status         string    `json:"status"`
	PaymentAccount string    `json:"payment_account"`
	CreatedAt      time.Time `json:"created_at"`
}

// Refund represents a row in the refunds table.
type Refund struct {
	RefundID      string    `json:"refund_id"`
	OrderID       string    `json:"order_id"`
	Amount        float64   `json:"amount"`
	RefundAccount string    `json:"refund_account"`
	TraceID       string    `json:"trace_id"`
	CreatedAt     time.Time `json:"created_at"`
}

// Store unifies business tables (orders/refunds) and audit tables (traces/trace_steps).
type Store interface {
	trace.Repository
	GetOrder(ctx context.Context, orderID string) (Order, error)
	ListOrders(ctx context.Context) ([]Order, error)
	CreateRefund(ctx context.Context, refund Refund) error
	ListRefunds(ctx context.Context) ([]Refund, error)
	Snapshot(ctx context.Context) (map[string]any, error)
	Close()
}
