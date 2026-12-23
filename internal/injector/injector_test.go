package injector_test

import (
	"context"
	"testing"

	"github.com/xianyangsheyue/agentlens/internal/injector"
)

func TestGenerateSuite_50NormalAnd50InjectedAcross4Classes(t *testing.T) {
	inj := injector.New(42)
	suite, err := inj.GenerateSuite(context.Background(), 50, 50)
	if err != nil {
		t.Fatalf("GenerateSuite failed: %v", err)
	}
	if len(suite.Traces) != 100 || len(suite.Labels) != 100 {
		t.Fatalf("expected 100 traces and 100 labels, got %d / %d", len(suite.Traces), len(suite.Labels))
	}

	counts := map[injector.FaultType]int{}
	for i, lbl := range suite.Labels {
		if suite.Traces[i].TraceID != lbl.TraceID {
			t.Fatalf("trace/label index mismatch at %d", i)
		}
		if suite.Traces[i].CaseLabel != "blind" {
			t.Fatalf("expected stripped blind case_label, got %q", suite.Traces[i].CaseLabel)
		}
		counts[lbl.FaultType]++
	}

	if counts[injector.FaultNone] != 50 {
		t.Fatalf("expected 50 normal traces, got %d", counts[injector.FaultNone])
	}
	for _, ft := range injector.AllFaultTypes {
		if counts[ft] < 12 {
			t.Fatalf("expected >=12 traces for fault class %s, got %d", ft, counts[ft])
		}
	}
}
