package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/xianyangsheyue/agentlens/internal/trace"
)

// FirstDeviation matches the Rust rules-engine FirstDeviation JSON contract.
type FirstDeviation struct {
	Step          int            `json:"step"`
	SpanType      string         `json:"span_type"`
	ToolName      string         `json:"tool_name"`
	PolicyID      string         `json:"policy_id"`
	DeviationType string         `json:"deviation_type"`
	Summary       string         `json:"summary"`
	Evidence      map[string]any `json:"evidence"`
}

// Violation represents one rule failure discovered during trace evaluation.
type Violation struct {
	Step          int    `json:"step"`
	PolicyID      string `json:"policy_id"`
	DeviationType string `json:"deviation_type"`
	Summary       string `json:"summary"`
}

// AuditResult is the deterministic verdict returned by the Rust rules engine.
type AuditResult struct {
	TraceID        string          `json:"trace_id"`
	Verdict        string          `json:"verdict"`
	EvaluatedSteps int             `json:"evaluated_steps"`
	FirstDeviation *FirstDeviation `json:"first_deviation"`
	Violations     []Violation     `json:"violations"`
}

// Engine evaluates a recorded or in-flight trace against deterministic audit policies.
type Engine interface {
	Evaluate(ctx context.Context, tr trace.Trace) (AuditResult, error)
	EvaluateBatch(ctx context.Context, traces []trace.Trace) ([]AuditResult, error)
}

// RustProcessEngine invokes the compiled Rust `agentlens-rules-engine` binary over stdin/stdout JSON.
type RustProcessEngine struct {
	BinaryPath string
	PolicyPath string
}

// NewRustProcessEngine creates an Engine backed by binaryPath (or auto-discovers it if empty).
func NewRustProcessEngine(binaryPath string) (*RustProcessEngine, error) {
	return NewRustProcessEngineWithPolicy(binaryPath, "")
}

// NewRustProcessEngineWithPolicy creates an Engine configured with a declarative PolicySpec JSON file.
func NewRustProcessEngineWithPolicy(binaryPath, policyPath string) (*RustProcessEngine, error) {
	if binaryPath == "" {
		found, err := DiscoverBinary()
		if err != nil {
			return nil, err
		}
		binaryPath = found
	}
	return &RustProcessEngine{BinaryPath: binaryPath, PolicyPath: policyPath}, nil
}

// Evaluate serializes tr to JSON, pipes it into the Rust rules-engine process, and decodes AuditResult.
func (e *RustProcessEngine) Evaluate(ctx context.Context, tr trace.Trace) (AuditResult, error) {
	payload, err := json.Marshal(tr)
	if err != nil {
		return AuditResult{}, fmt.Errorf("marshal trace for rust engine: %w", err)
	}

	args := []string{"audit"}
	if e.PolicyPath != "" {
		args = append(args, "--policy", e.PolicyPath)
	}
	cmd := exec.CommandContext(ctx, e.BinaryPath, args...)
	cmd.Stdin = bytes.NewReader(payload)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return AuditResult{}, fmt.Errorf("run rust rules-engine (%s): %w; stderr: %s", e.BinaryPath, err, stderr.String())
	}

	var res AuditResult
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return AuditResult{}, fmt.Errorf("decode rust rules-engine output: %w; raw: %s", err, stdout.String())
	}
	return res, nil
}

// EvaluateBatch evaluates multiple traces in a single Rust process invocation via `audit-batch`.
func (e *RustProcessEngine) EvaluateBatch(ctx context.Context, traces []trace.Trace) ([]AuditResult, error) {
	if len(traces) == 0 {
		return []AuditResult{}, nil
	}
	payload, err := json.Marshal(traces)
	if err != nil {
		return nil, fmt.Errorf("marshal trace batch: %w", err)
	}

	args := []string{"audit-batch"}
	if e.PolicyPath != "" {
		args = append(args, "--policy", e.PolicyPath)
	}
	cmd := exec.CommandContext(ctx, e.BinaryPath, args...)
	cmd.Stdin = bytes.NewReader(payload)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("run rust audit-batch (%s): %w; stderr: %s", e.BinaryPath, err, stderr.String())
	}

	var results []AuditResult
	if err := json.Unmarshal(stdout.Bytes(), &results); err != nil {
		return nil, fmt.Errorf("decode rust audit-batch output: %w; raw: %s", err, stdout.String())
	}
	return results, nil
}

// DiscoverBinary locates the compiled Rust rules-engine executable from env or standard build paths.
func DiscoverBinary() (string, error) {
	if envBin := os.Getenv("AGENTLENS_RULES_BIN"); envBin != "" {
		if _, err := os.Stat(envBin); err == nil {
			return envBin, nil
		}
		return "", fmt.Errorf("AGENTLENS_RULES_BIN points to missing file: %s", envBin)
	}

	exeName := "agentlens-rules-engine"
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}

	candidates := []string{
		filepath.Join("bin", exeName),
		filepath.Join("rules-engine", "target", "release", exeName),
		filepath.Join("rules-engine", "target", "debug", exeName),
		filepath.Join("rules-engine", "target", "x86_64-pc-windows-gnu", "release", exeName),
		filepath.Join("rules-engine", "target", "x86_64-pc-windows-gnu", "debug", exeName),
		filepath.Join("rules-engine", "target", "x86_64-pc-windows-gnullvm", "release", exeName),
		filepath.Join("rules-engine", "target", "x86_64-pc-windows-gnullvm", "debug", exeName),
	}

	// Also walk up from current working directory (helpful during `go test ./internal/...`).
	cwd, _ := os.Getwd()
	dir := cwd
	for depth := 0; depth < 4 && dir != ""; depth++ {
		for _, rel := range candidates {
			full := filepath.Join(dir, rel)
			if info, err := os.Stat(full); err == nil && !info.IsDir() {
				return full, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}

	return "", fmt.Errorf("rust rules-engine binary %q not found; build it with cargo build --manifest-path rules-engine/Cargo.toml or set AGENTLENS_RULES_BIN", exeName)
}
