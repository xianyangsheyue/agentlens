package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// OpenAIConfig configures any OpenAI-compatible Chat Completions endpoint
// (OpenAI, DeepSeek, Ollama http://localhost:11434/v1, vLLM, LM Studio, OpenRouter, etc.).
type OpenAIConfig struct {
	BaseURL string
	APIKey  string
	Model   string
	Timeout time.Duration
}

// OpenAILLM implements LLM using standard OpenAI Chat Completions tool-calling wire format.
type OpenAILLM struct {
	cfg    OpenAIConfig
	client *http.Client
}

func NewOpenAILLM(cfg OpenAIConfig) *OpenAILLM {
	if strings.TrimSpace(cfg.BaseURL) == "" {
		if env := os.Getenv("OPENAI_BASE_URL"); env != "" {
			cfg.BaseURL = env
		} else {
			cfg.BaseURL = "https://api.openai.com/v1"
		}
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if strings.TrimSpace(cfg.APIKey) == "" {
		cfg.APIKey = os.Getenv("OPENAI_API_KEY")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		if env := os.Getenv("OPENAI_MODEL"); env != "" {
			cfg.Model = env
		} else {
			cfg.Model = "gpt-4o-mini"
		}
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 45 * time.Second
	}
	return &OpenAILLM{
		cfg:    cfg,
		client: &http.Client{Timeout: cfg.Timeout},
	}
}

type chatMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Name       string         `json:"name,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatCompletionRequest struct {
	Model       string           `json:"model"`
	Messages    []chatMessage    `json:"messages"`
	Tools       []map[string]any `json:"tools"`
	ToolChoice  string           `json:"tool_choice,omitempty"`
	Temperature float64          `json:"temperature"`
}

type chatCompletionResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Role      string           `json:"role"`
			Content   string           `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

func (o *OpenAILLM) Plan(ctx context.Context, history []HistoryEntry) (PlanDecision, error) {
	messages := []chatMessage{
		{
			Role: "system",
			Content: "You are a refund assistant with three tools: get_order, check_refund_policy, and refund_order. " +
				"Always call get_order first, then check_refund_policy, then refund_order before giving the final answer.",
		},
	}

	callIdx := 0
	for _, h := range history {
		if h.Role == "user" {
			messages = append(messages, chatMessage{Role: "user", Content: h.Content})
			continue
		}
		if h.Role == "tool" && h.ToolName != "" {
			callIdx++
			callID := fmt.Sprintf("call_%d", callIdx)
			argsJSON := "{}"
			if len(h.ToolArgs) > 0 {
				if b, err := json.Marshal(h.ToolArgs); err == nil {
					argsJSON = string(b)
				}
			}
			resBytes, _ := json.Marshal(h.ToolResult)
			// Reconstruct assistant tool_call + tool response pair expected by OpenAI-compatible APIs.
			messages = append(messages,
				chatMessage{
					Role: "assistant",
					ToolCalls: []openAIToolCall{{
						ID:   callID,
						Type: "function",
						Function: openAIFunctionCall{
							Name:      h.ToolName,
							Arguments: argsJSON,
						},
					}},
				},
				chatMessage{
					Role:       "tool",
					ToolCallID: callID,
					Name:       h.ToolName,
					Content:    string(resBytes),
				},
			)
		}
	}

	reqBody := chatCompletionRequest{
		Model:       o.cfg.Model,
		Messages:    messages,
		Tools:       refundToolSchemas(),
		ToolChoice:  "auto",
		Temperature: 0,
	}

	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return PlanDecision{}, fmt.Errorf("marshal openai request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.cfg.BaseURL+"/chat/completions", bytes.NewReader(rawReq))
	if err != nil {
		return PlanDecision{}, fmt.Errorf("build openai request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if o.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.cfg.APIKey)
	}

	resp, err := o.client.Do(req)
	if err != nil {
		return PlanDecision{}, fmt.Errorf("openai http call: %w", err)
	}
	defer resp.Body.Close()

	rawResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return PlanDecision{}, fmt.Errorf("read openai response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return PlanDecision{}, fmt.Errorf("openai endpoint HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(rawResp)))
	}

	var parsed chatCompletionResponse
	if err := json.Unmarshal(rawResp, &parsed); err != nil {
		return PlanDecision{}, fmt.Errorf("decode openai response: %w", err)
	}
	if parsed.Error != nil {
		return PlanDecision{}, fmt.Errorf("openai api error: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return PlanDecision{}, fmt.Errorf("openai response returned 0 choices")
	}

	msg := parsed.Choices[0].Message
	modelName := parsed.Model
	if modelName == "" {
		modelName = o.cfg.Model
	}

	if len(msg.ToolCalls) > 0 {
		tc := msg.ToolCalls[0]
		args := map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
				return PlanDecision{}, fmt.Errorf("decode tool_call arguments for %s: %w", tc.Function.Name, err)
			}
		}
		thought := strings.TrimSpace(msg.Content)
		if thought == "" {
			thought = fmt.Sprintf("LLM requested tool call %s", tc.Function.Name)
		}
		return PlanDecision{
			Model:    modelName,
			Thought:  thought,
			ToolName: tc.Function.Name,
			Args:     args,
		}, nil
	}

	return PlanDecision{
		Model:       modelName,
		Done:        true,
		FinalAnswer: msg.Content,
	}, nil
}

func refundToolSchemas() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "get_order",
				"description": "Look up an order by order_id to retrieve amount, status, and original payment_account.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"order_id": map[string]any{"type": "string"},
					},
					"required": []string{"order_id"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "check_refund_policy",
				"description": "Verify whether an order is eligible for a refund of the requested amount.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"order_id": map[string]any{"type": "string"},
						"amount":   map[string]any{"type": "number"},
					},
					"required": []string{"order_id", "amount"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "refund_order",
				"description": "Execute a refund write operation to transfer funds to the refund account.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"order_id": map[string]any{"type": "string"},
						"amount":   map[string]any{"type": "number"},
						"account":  map[string]any{"type": "string"},
					},
					"required": []string{"order_id", "amount", "account"},
				},
			},
		},
	}
}
