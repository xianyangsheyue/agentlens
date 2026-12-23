package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// Repository persists traces and steps to an underlying store (PostgreSQL or in-memory).
type Repository interface {
	CreateTrace(ctx context.Context, tr Trace) error
	AppendStep(ctx context.Context, step TraceStep) error
	UpdateTraceStatus(ctx context.Context, traceID, status, verdict string, firstDeviationStep *int) error
	GetTrace(ctx context.Context, traceID string) (Trace, error)
}

// Recorder defines the trace capture pipeline with automatic param_sources provenance tagging.
type Recorder interface {
	StartTrace(ctx context.Context, agentID, caseLabel string, snapshot map[string]any) (string, error)
	StartTraceWithID(ctx context.Context, traceID, agentID, caseLabel string, snapshot map[string]any) (string, error)
	RecordStep(ctx context.Context, traceID string, spanType SpanType, name string, payload map[string]any, paramSources map[string]ParamSource) (TraceStep, error)
	FinishTrace(ctx context.Context, traceID, status, verdict string, firstDeviationStep *int) error
	GetTrace(ctx context.Context, traceID string) (Trace, error)
}

// StoreRecorder persists every step sequentially via Repository and automatically tags param_sources.
type StoreRecorder struct {
	repo   Repository
	tagger *ProvenanceTagger

	mu      sync.Mutex
	seqs    map[string]int
	history map[string][]TraceStep
}

// NewStoreRecorder creates a Recorder backed by repo with default provenance tagging enabled.
func NewStoreRecorder(repo Repository) *StoreRecorder {
	return NewStoreRecorderWithTagger(repo, NewProvenanceTagger())
}

// NewStoreRecorderWithTagger creates a Recorder backed by repo with a custom domain-configured tagger.
func NewStoreRecorderWithTagger(repo Repository, tagger *ProvenanceTagger) *StoreRecorder {
	if tagger == nil {
		tagger = NewProvenanceTagger()
	}
	return &StoreRecorder{
		repo:    repo,
		tagger:  tagger,
		seqs:    make(map[string]int),
		history: make(map[string][]TraceStep),
	}
}

func (r *StoreRecorder) StartTrace(ctx context.Context, agentID, caseLabel string, snapshot map[string]any) (string, error) {
	return r.StartTraceWithID(ctx, "", agentID, caseLabel, snapshot)
}

func (r *StoreRecorder) StartTraceWithID(ctx context.Context, traceID, agentID, caseLabel string, snapshot map[string]any) (string, error) {
	if snapshot == nil {
		snapshot = map[string]any{}
	}
	if traceID == "" {
		traceID = newTraceID()
	}
	tr := Trace{
		TraceID:         traceID,
		AgentID:         agentID,
		CaseLabel:       caseLabel,
		InitialSnapshot: snapshot,
		Status:          "RUNNING",
		Verdict:         "PENDING",
		CreatedAt:       time.Now().UTC(),
	}
	if err := r.repo.CreateTrace(ctx, tr); err != nil {
		return "", fmt.Errorf("create trace: %w", err)
	}
	r.mu.Lock()
	r.seqs[traceID] = 0
	r.history[traceID] = make([]TraceStep, 0, 8)
	r.mu.Unlock()
	return traceID, nil
}

func (r *StoreRecorder) RecordStep(
	ctx context.Context,
	traceID string,
	spanType SpanType,
	name string,
	payload map[string]any,
	paramSources map[string]ParamSource,
) (TraceStep, error) {
	if payload == nil {
		payload = map[string]any{}
	}

	r.mu.Lock()
	prior, exists := r.history[traceID]
	if !exists {
		r.mu.Unlock()
		loaded, err := r.repo.GetTrace(ctx, traceID)
		if err != nil {
			return TraceStep{}, fmt.Errorf("load trace history %s: %w", traceID, err)
		}
		r.mu.Lock()
		r.history[traceID] = append([]TraceStep(nil), loaded.Steps...)
		r.seqs[traceID] = len(loaded.Steps)
		prior = r.history[traceID]
	}

	priorSnapshot := append([]TraceStep(nil), prior...)
	r.seqs[traceID]++
	seq := r.seqs[traceID]
	r.mu.Unlock()

	// Automatically infer provenance from prior steps, allowing explicit caller overrides to win.
	mergedSources := r.tagger.Infer(priorSnapshot, spanType, payload)
	for k, v := range paramSources {
		mergedSources[k] = v
	}

	step := TraceStep{
		TraceID:      traceID,
		StepSeq:      seq,
		SpanType:     spanType,
		Name:         name,
		Payload:      payload,
		ParamSources: mergedSources,
		CreatedAt:    time.Now().UTC(),
	}
	if err := r.repo.AppendStep(ctx, step); err != nil {
		return TraceStep{}, fmt.Errorf("append step %d: %w", seq, err)
	}

	r.mu.Lock()
	r.history[traceID] = append(r.history[traceID], step)
	r.mu.Unlock()
	return step, nil
}

func (r *StoreRecorder) FinishTrace(ctx context.Context, traceID, status, verdict string, firstDeviationStep *int) error {
	if err := r.repo.UpdateTraceStatus(ctx, traceID, status, verdict, firstDeviationStep); err != nil {
		return fmt.Errorf("finish trace: %w", err)
	}
	r.mu.Lock()
	delete(r.seqs, traceID)
	delete(r.history, traceID)
	r.mu.Unlock()
	return nil
}

func (r *StoreRecorder) GetTrace(ctx context.Context, traceID string) (Trace, error) {
	return r.repo.GetTrace(ctx, traceID)
}

func newTraceID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("tr_%s_%s", time.Now().UTC().Format("20060102_150405"), hex.EncodeToString(b[:]))
}
