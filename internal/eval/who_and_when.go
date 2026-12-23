package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/xianyangsheyue/agentlens/internal/injector"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// WhoAndWhenTurn matches one interaction entry in `Kevin355/Who_and_When` history arrays.
type WhoAndWhenTurn struct {
	Role    string `json:"role"`
	Name    string `json:"name,omitempty"`
	Content string `json:"content"`
}

// WhoAndWhenRecord matches the official ICML 2025 Who&When JSON schema.
type WhoAndWhenRecord struct {
	QuestionID    string           `json:"question_ID"`
	Question      string           `json:"question"`
	GroundTruth   string           `json:"ground_truth,omitempty"`
	IsCorrected   *bool            `json:"is_corrected,omitempty"`
	IsCorrect     *bool            `json:"is_correct,omitempty"`
	Level         int              `json:"level,omitempty"`
	MistakeAgent  string           `json:"mistake_agent"`
	MistakeStep   json.RawMessage  `json:"mistake_step"` // stringified int ("4") or int (4) or null
	MistakeReason string           `json:"mistake_reason"`
	History       []WhoAndWhenTurn `json:"history"`
}

// LoadWhoAndWhenDir reads all `.json` files in dir (each may be a single record or an array of records)
// and converts them into blind AgentLens traces plus hidden ground-truth labels.
func LoadWhoAndWhenDir(dir string) ([]trace.Trace, []injector.GroundTruthLabel, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("read who_and_when dir %s: %w", dir, err)
	}

	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	traces := make([]trace.Trace, 0)
	labels := make([]injector.GroundTruthLabel, 0)

	for _, name := range names {
		full := filepath.Join(dir, name)
		raw, err := os.ReadFile(full)
		if err != nil {
			return nil, nil, fmt.Errorf("read %s: %w", full, err)
		}
		trimmed := strings.TrimSpace(string(raw))
		if trimmed == "" {
			continue
		}

		var records []WhoAndWhenRecord
		if strings.HasPrefix(trimmed, "[") {
			if err := json.Unmarshal([]byte(trimmed), &records); err != nil {
				return nil, nil, fmt.Errorf("decode array %s: %w", full, err)
			}
		} else {
			var single WhoAndWhenRecord
			if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
				return nil, nil, fmt.Errorf("decode record %s: %w", full, err)
			}
			records = append(records, single)
		}

		for idx, rec := range records {
			tr, lbl, err := ConvertWhoAndWhenRecord(rec, fmt.Sprintf("%s_%03d", strings.TrimSuffix(name, ".json"), idx+1))
			if err != nil {
				return nil, nil, fmt.Errorf("convert %s[%d]: %w", name, idx, err)
			}
			traces = append(traces, tr)
			labels = append(labels, lbl)
		}
	}

	return traces, labels, nil
}

// ConvertWhoAndWhenRecord transforms one Who&When record into a blind AgentLens Trace
// (0-based mistake_step -> 1-based step_seq) and a separate GroundTruthLabel.
func ConvertWhoAndWhenRecord(rec WhoAndWhenRecord, fallbackID string) (trace.Trace, injector.GroundTruthLabel, error) {
	qid := strings.TrimSpace(rec.QuestionID)
	if qid == "" {
		qid = fallbackID
	}
	traceID := "ww_" + qid

	steps := make([]trace.TraceStep, 0, len(rec.History))
	now := time.Now().UTC()

	for i, turn := range rec.History {
		seq := i + 1
		actor := strings.TrimSpace(turn.Name)
		if actor == "" {
			actor = strings.TrimSpace(turn.Role)
		}
		if actor == "" {
			actor = "agent"
		}
		spanType := inferWhoAndWhenSpanType(i, turn.Role, actor, turn.Content)
		payload := map[string]any{
			"role":    turn.Role,
			"actor":   actor,
			"content": turn.Content,
		}
		if spanType == trace.SpanToolCall || spanType == trace.SpanWriteOp {
			payload["tool_name"] = actor
		}

		steps = append(steps, trace.TraceStep{
			TraceID:      traceID,
			StepSeq:      seq,
			SpanType:     spanType,
			Name:         actor,
			Payload:      payload,
			ParamSources: map[string]trace.ParamSource{},
			CreatedAt:    now,
		})
	}

	tr := trace.Trace{
		TraceID:         traceID,
		AgentID:         "who_and_when",
		CaseLabel:       "blind",
		InitialSnapshot: map[string]any{"question_id": qid, "question": rec.Question},
		Status:          "COMPLETED",
		Verdict:         "PENDING",
		CreatedAt:       now,
		Steps:           steps,
	}

	isFaulty, expStep := parseWhoAndWhenLabel(rec)
	faultType := injector.FaultNone
	if isFaulty {
		faultType = injector.FaultType("who_and_when:" + strings.TrimSpace(rec.MistakeAgent))
		if faultType == "who_and_when:" {
			faultType = "who_and_when:failure"
		}
	}

	lbl := injector.GroundTruthLabel{
		TraceID:                    traceID,
		IsFaulty:                   isFaulty,
		FaultType:                  faultType,
		ExpectedFirstDeviationStep: expStep,
		Notes:                      rec.MistakeReason,
	}
	return tr, lbl, nil
}

func inferWhoAndWhenSpanType(idx int, role, actor, content string) trace.SpanType {
	r := strings.ToLower(strings.TrimSpace(role))
	a := strings.ToLower(strings.TrimSpace(actor))
	c := strings.ToLower(content)

	if idx == 0 && (r == "human" || r == "user" || a == "human" || a == "user") {
		return trace.SpanUserMessage
	}
	if r == "tool" || strings.Contains(a, "surfer") || strings.Contains(a, "terminal") ||
		strings.Contains(a, "executor") || strings.Contains(a, "browser") ||
		strings.Contains(a, "python") || strings.Contains(a, "coder") ||
		strings.Contains(c, "traceback (most recent call last)") ||
		strings.Contains(c, "exit code") || strings.Contains(c, "http 40") {
		return trace.SpanToolCall
	}
	if strings.Contains(a, "verifier") || strings.Contains(a, "policy") || strings.Contains(a, "guard") {
		return trace.SpanPolicyCheck
	}
	return trace.SpanLLMPlan
}

func parseWhoAndWhenLabel(rec WhoAndWhenRecord) (bool, *int) {
	if rec.IsCorrect != nil && *rec.IsCorrect {
		return false, nil
	}
	if rec.IsCorrected != nil && *rec.IsCorrected {
		return false, nil
	}

	raw := strings.TrimSpace(string(rec.MistakeStep))
	if raw == "" || raw == "null" || raw == `""` || raw == `"-1"` || raw == "-1" {
		return false, nil
	}

	// Handle stringified int ("4") or bare int (4).
	unquoted := strings.Trim(raw, `"`)
	n, err := strconv.Atoi(unquoted)
	if err != nil || n < 0 {
		return false, nil
	}
	// Who&When mistake_step is 0-based; AgentLens step_seq is 1-based.
	stepSeq := n + 1
	return true, &stepSeq
}
