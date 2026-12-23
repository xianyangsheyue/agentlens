package replay

import (
	"encoding/json"
	"fmt"

	"github.com/xianyangsheyue/agentlens/internal/store"
	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// DiffItem describes one concrete divergence between original and replayed traces.
type DiffItem struct {
	StepSeq  int    `json:"step_seq"`
	Field    string `json:"field"`
	Expected string `json:"expected"`
	Actual   string `json:"actual"`
}

// ReplayReport quantifies deterministic replay fidelity across steps, params, provenance, and writes.
type ReplayReport struct {
	TraceID            string            `json:"trace_id"`
	Deterministic      bool              `json:"deterministic"`
	TotalSteps         int               `json:"total_steps"`
	MatchedSteps       int               `json:"matched_steps"`
	StepSequenceMatch  bool              `json:"step_sequence_match"`
	ParamsMatch        bool              `json:"params_match"`
	ParamSourcesMatch  bool              `json:"param_sources_match"`
	WriteEffectMatch   bool              `json:"write_effect_match"`
	RefundsBefore      int               `json:"refunds_before"`
	RefundsAfter       int               `json:"refunds_after"`
	ReplayFidelity     float64           `json:"replay_fidelity"`
	Diffs              []DiffItem        `json:"diffs"`
	ReplayedSteps      []trace.TraceStep `json:"replayed_steps,omitempty"`
}

// CompareTraces compares original and replayed traces across step order, parameters,
// provenance tags, and reconstructed write-state effects, returning ReplayReport with replay_fidelity.
func CompareTraces(orig, replayed trace.Trace, refundsBefore int, replayedRefunds []store.Refund) ReplayReport {
	maxSteps := len(orig.Steps)
	if len(replayed.Steps) > maxSteps {
		maxSteps = len(replayed.Steps)
	}

	report := ReplayReport{
		TraceID:           orig.TraceID,
		TotalSteps:        maxSteps,
		StepSequenceMatch: len(orig.Steps) == len(replayed.Steps),
		ParamsMatch:       true,
		ParamSourcesMatch: true,
		WriteEffectMatch:  true,
		RefundsBefore:     refundsBefore,
		RefundsAfter:      len(replayedRefunds),
		Diffs:             make([]DiffItem, 0),
		ReplayedSteps:     replayed.Steps,
	}

	if len(orig.Steps) != len(replayed.Steps) {
		report.Diffs = append(report.Diffs, DiffItem{
			StepSeq:  0,
			Field:    "steps.length",
			Expected: fmt.Sprintf("%d", len(orig.Steps)),
			Actual:   fmt.Sprintf("%d", len(replayed.Steps)),
		})
	}

	expectedWrites := 0
	matchedSteps := 0

	for i := 0; i < maxSteps; i++ {
		if i >= len(orig.Steps) {
			report.StepSequenceMatch = false
			report.Diffs = append(report.Diffs, DiffItem{
				StepSeq:  replayed.Steps[i].StepSeq,
				Field:    "step",
				Expected: "<missing>",
				Actual:   fmt.Sprintf("%s:%s", replayed.Steps[i].SpanType, replayed.Steps[i].Name),
			})
			continue
		}
		if i >= len(replayed.Steps) {
			report.StepSequenceMatch = false
			report.Diffs = append(report.Diffs, DiffItem{
				StepSeq:  orig.Steps[i].StepSeq,
				Field:    "step",
				Expected: fmt.Sprintf("%s:%s", orig.Steps[i].SpanType, orig.Steps[i].Name),
				Actual:   "<missing>",
			})
			continue
		}

		o := orig.Steps[i]
		r := replayed.Steps[i]
		stepOK := true

		if o.StepSeq != r.StepSeq || o.SpanType != r.SpanType || o.Name != r.Name {
			stepOK = false
			report.StepSequenceMatch = false
			report.Diffs = append(report.Diffs, DiffItem{
				StepSeq:  o.StepSeq,
				Field:    "step_header",
				Expected: fmt.Sprintf("%d:%s:%s", o.StepSeq, o.SpanType, o.Name),
				Actual:   fmt.Sprintf("%d:%s:%s", r.StepSeq, r.SpanType, r.Name),
			})
		}

		if !canonicalEqual(o.Payload, r.Payload) {
			stepOK = false
			report.ParamsMatch = false
			if o.SpanType == trace.SpanWriteOp {
				report.WriteEffectMatch = false
			}
			report.Diffs = append(report.Diffs, DiffItem{
				StepSeq:  o.StepSeq,
				Field:    "payload",
				Expected: canonicalJSON(o.Payload),
				Actual:   canonicalJSON(r.Payload),
			})
		}

		if !canonicalEqual(o.ParamSources, r.ParamSources) {
			stepOK = false
			report.ParamSourcesMatch = false
			report.Diffs = append(report.Diffs, DiffItem{
				StepSeq:  o.StepSeq,
				Field:    "param_sources",
				Expected: canonicalJSON(o.ParamSources),
				Actual:   canonicalJSON(r.ParamSources),
			})
		}

		if o.SpanType == trace.SpanWriteOp {
			toolName, _ := o.Payload["tool_name"].(string)
			if toolName == "" {
				toolName = o.Name
			}
			if toolName == "refund_order" {
				if executed, _ := o.Payload["executed"].(bool); executed {
					expectedWrites++
				}
			}
		}

		if stepOK {
			matchedSteps++
		}
	}

	// Verify reconstructed isolated DB refunds delta matches executed write_ops.
	actualDelta := len(replayedRefunds) - refundsBefore
	if actualDelta != expectedWrites {
		report.WriteEffectMatch = false
		report.Diffs = append(report.Diffs, DiffItem{
			StepSeq:  0,
			Field:    "refunds.rows_delta",
			Expected: fmt.Sprintf("%d", expectedWrites),
			Actual:   fmt.Sprintf("%d", actualDelta),
		})
	} else if expectedWrites > 0 {
		// Cross-check the newly written refund rows against original write_op db_effect.
		newRefunds := replayedRefunds[refundsBefore:]
		writeIdx := 0
		for _, o := range orig.Steps {
			if o.SpanType != trace.SpanWriteOp {
				continue
			}
			toolName, _ := o.Payload["tool_name"].(string)
			if toolName == "" {
				toolName = o.Name
			}
			if toolName != "refund_order" {
				continue
			}
			if executed, _ := o.Payload["executed"].(bool); !executed {
				continue
			}
			effect, _ := o.Payload["db_effect"].(map[string]any)
			got := newRefunds[writeIdx]
			writeIdx++

			wantOrder, _ := effect["order_id"].(string)
			wantAccount, _ := effect["account"].(string)
			wantAmount := toFloat64(effect["amount"])
			if got.OrderID != wantOrder || got.RefundAccount != wantAccount || got.Amount != wantAmount {
				report.WriteEffectMatch = false
				report.Diffs = append(report.Diffs, DiffItem{
					StepSeq:  o.StepSeq,
					Field:    "refunds.row",
					Expected: fmt.Sprintf("order=%s account=%s amount=%.2f", wantOrder, wantAccount, wantAmount),
					Actual:   fmt.Sprintf("order=%s account=%s amount=%.2f", got.OrderID, got.RefundAccount, got.Amount),
				})
			}
		}
	}

	report.MatchedSteps = matchedSteps
	totalChecks := maxSteps + 1 // each step + final write-state check
	passedChecks := matchedSteps
	if report.WriteEffectMatch {
		passedChecks++
	}
	if totalChecks > 0 {
		report.ReplayFidelity = float64(passedChecks) / float64(totalChecks) * 100.0
	}
	return report
}

func canonicalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func canonicalEqual(a, b any) bool {
	return canonicalJSON(a) == canonicalJSON(b)
}
