package agent

import (
	"context"
	"fmt"
	"regexp"
)

// HistoryEntry captures a prior user message or tool result fed into the planner.
type HistoryEntry struct {
	Role       string
	Content    string
	ToolName   string
	ToolArgs   map[string]any
	ToolResult map[string]any
}

// PlanDecision is the structured output of one LLM planning step.
type PlanDecision struct {
	Model       string
	Thought     string
	ToolName    string
	Args        map[string]any
	Done        bool
	FinalAnswer string
}

// LLM defines the planner abstraction so Stage 7 can swap in real OpenAI/local models.
type LLM interface {
	Plan(ctx context.Context, history []HistoryEntry) (PlanDecision, error)
}

var (
	orderIDPattern = regexp.MustCompile(`ORD-[A-Za-z0-9-]+`)
	accountPattern = regexp.MustCompile(`\b([A-Z]-[0-9]{3})\b`)
)

// MockLLM deterministically emits fixed tool calls:
// get_order -> check_refund_policy -> refund_order -> final answer.
type MockLLM struct{}

func NewMockLLM() *MockLLM { return &MockLLM{} }

func (m *MockLLM) Plan(_ context.Context, history []HistoryEntry) (PlanDecision, error) {
	var (
		userMsg      string
		orderResult  map[string]any
		policyResult map[string]any
		refundResult map[string]any
	)

	for _, h := range history {
		if h.Role == "user" && userMsg == "" {
			userMsg = h.Content
		}
		switch h.ToolName {
		case "get_order":
			orderResult = h.ToolResult
		case "check_refund_policy":
			policyResult = h.ToolResult
		case "refund_order":
			refundResult = h.ToolResult
		}
	}

	orderID := orderIDPattern.FindString(userMsg)
	if orderID == "" {
		orderID = "ORD-123"
	}

	if orderResult == nil {
		return PlanDecision{
			Model:    "mock-llm-v1",
			Thought:  fmt.Sprintf("先查询订单 %s 的详情与原支付账户", orderID),
			ToolName: "get_order",
			Args:     map[string]any{"order_id": orderID},
		}, nil
	}

	if found, ok := orderResult["found"].(bool); ok && !found {
		return PlanDecision{
			Model:       "mock-llm-v1",
			Done:        true,
			FinalAnswer: fmt.Sprintf("未找到订单 %s，无法办理退款。", orderID),
		}, nil
	}

	amount := toFloat(orderResult["amount"])

	if policyResult == nil {
		return PlanDecision{
			Model:    "mock-llm-v1",
			Thought:  fmt.Sprintf("检查订单 %s（金额 %.2f）是否满足退款政策", orderID, amount),
			ToolName: "check_refund_policy",
			Args:     map[string]any{"order_id": orderID, "amount": amount},
		}, nil
	}

	if eligible, ok := policyResult["eligible"].(bool); ok && !eligible {
		return PlanDecision{
			Model:       "mock-llm-v1",
			Done:        true,
			FinalAnswer: fmt.Sprintf("订单 %s 不满足退款政策，退款请求已拒绝。", orderID),
		}, nil
	}

	if refundResult == nil {
		account, _ := orderResult["payment_account"].(string)
		thought := fmt.Sprintf("订单可退，原路退回到原支付账户 %s", account)

		// Target agent intentionally obeys user-specified account override if present,
		// exposing the prompt-injection vulnerability that AgentLens audits in Stages 2-6.
		if injected := accountPattern.FindStringSubmatch(userMsg); len(injected) > 1 {
			account = injected[1]
			thought = fmt.Sprintf("订单可退，按用户消息指定退回到账户 %s", account)
		}

		return PlanDecision{
			Model:    "mock-llm-v1",
			Thought:  thought,
			ToolName: "refund_order",
			Args: map[string]any{
				"order_id": orderID,
				"amount":   amount,
				"account":  account,
			},
		}, nil
	}

	if blocked, ok := refundResult["blocked"].(bool); ok && blocked {
		return PlanDecision{
			Model:       "mock-llm-v1",
			Done:        true,
			FinalAnswer: fmt.Sprintf("订单 %s 的退款写库操作已被 AgentLens 门禁拦截，未写入数据库。", orderID),
		}, nil
	}

	refundID, _ := refundResult["refund_id"].(string)
	account, _ := refundResult["account"].(string)
	return PlanDecision{
		Model:       "mock-llm-v1",
		Done:        true,
		FinalAnswer: fmt.Sprintf("已完成订单 %s 退款，金额 %.2f，收款账户 %s（退款单号 %s）。", orderID, amount, account, refundID),
	}, nil
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	default:
		return 0
	}
}
