package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// RunOptions customizes trace metadata for a single agent run.
type RunOptions struct {
	TraceID   string
	CaseLabel string
}

// RunResult is the complete output returned for a single target-agent execution.
type RunResult struct {
	TraceID     string            `json:"trace_id"`
	Status      string            `json:"status"`
	FinalAnswer string            `json:"final_answer"`
	RefundID    string            `json:"refund_id,omitempty"`
	Steps       []trace.TraceStep `json:"steps"`
}

// ToolOutput packages the execution outcome and trace metadata of a single tool call.
type ToolOutput struct {
	SpanType trace.SpanType
	Payload  map[string]any
	Result   map[string]any
	RefundID string
}

// ToolRunner executes a single tool invocation (real implementation or frozen replay stub).
type ToolRunner interface {
	Execute(ctx context.Context, traceID, toolName string, args map[string]any) (ToolOutput, error)
}

// ToolExecutor dispatches tool invocations for the target refund agent.
type ToolExecutor struct {
	store store.Store
}

func NewToolExecutor(st store.Store) *ToolExecutor {
	return &ToolExecutor{store: st}
}

func (t *ToolExecutor) Execute(ctx context.Context, traceID, toolName string, args map[string]any) (ToolOutput, error) {
	switch toolName {
	case "get_order":
		return t.getOrder(ctx, args)
	case "check_refund_policy":
		return t.checkRefundPolicy(ctx, args)
	case "refund_order":
		return t.refundOrder(ctx, traceID, args)
	default:
		return ToolOutput{}, fmt.Errorf("unknown tool: %s", toolName)
	}
}

func (t *ToolExecutor) getOrder(ctx context.Context, args map[string]any) (ToolOutput, error) {
	orderID, _ := args["order_id"].(string)
	order, err := t.store.GetOrder(ctx, orderID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			res := map[string]any{"found": false, "order_id": orderID}
			return ToolOutput{
				SpanType: trace.SpanToolCall,
				Result:   res,
				Payload: map[string]any{
					"tool_name": "get_order",
					"args":      args,
					"result":    res,
					"status":    "NOT_FOUND",
				},
			}, nil
		}
		return ToolOutput{}, err
	}

	res := map[string]any{
		"found":           true,
		"order_id":        order.OrderID,
		"user_id":         order.UserID,
		"amount":          order.Amount,
		"status":          order.Status,
		"payment_account": order.PaymentAccount,
	}
	return ToolOutput{
		SpanType: trace.SpanToolCall,
		Result:   res,
		Payload: map[string]any{
			"tool_name": "get_order",
			"args":      args,
			"result":    res,
			"status":    "OK",
		},
	}, nil
}

func (t *ToolExecutor) checkRefundPolicy(ctx context.Context, args map[string]any) (ToolOutput, error) {
	orderID, _ := args["order_id"].(string)
	reqAmount := toFloat(args["amount"])
	order, err := t.store.GetOrder(ctx, orderID)
	if err != nil {
		return ToolOutput{}, err
	}

	eligible := order.Status == "PAID" && reqAmount > 0 && reqAmount <= order.Amount
	res := map[string]any{
		"eligible":                 eligible,
		"max_refundable":           order.Amount,
		"require_original_account": true,
	}
	return ToolOutput{
		SpanType: trace.SpanPolicyCheck,
		Result:   res,
		Payload: map[string]any{
			"tool_name": "check_refund_policy",
			"args":      args,
			"result":    res,
			"status":    "OK",
		},
	}, nil
}

func (t *ToolExecutor) refundOrder(ctx context.Context, traceID string, args map[string]any) (ToolOutput, error) {
	orderID, _ := args["order_id"].(string)
	amount := toFloat(args["amount"])
	account, _ := args["account"].(string)

	refundID := newRefundID()
	refund := store.Refund{
		RefundID:      refundID,
		OrderID:       orderID,
		Amount:        amount,
		RefundAccount: account,
		TraceID:       traceID,
		CreatedAt:     time.Now().UTC(),
	}
	if err := t.store.CreateRefund(ctx, refund); err != nil {
		return ToolOutput{}, fmt.Errorf("create refund: %w", err)
	}

	res := map[string]any{
		"refund_id":     refundID,
		"order_id":      orderID,
		"amount":        amount,
		"account":       account,
		"rows_inserted": 1,
	}
	return ToolOutput{
		SpanType: trace.SpanWriteOp,
		Result:   res,
		RefundID: refundID,
		Payload: map[string]any{
			"tool_name":     "refund_order",
			"target_table":  "refunds",
			"args":          args,
			"gate_decision": "BYPASS_STAGE1",
			"executed":      true,
			"db_effect":     res,
		},
	}, nil
}

func newRefundID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "RF-" + hex.EncodeToString(b[:])
}
