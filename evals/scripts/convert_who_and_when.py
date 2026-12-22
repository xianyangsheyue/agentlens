#!/usr/bin/env python3
"""Convert official Who&When (Kevin355/Who_and_When) JSON logs to AgentLens Trace JSON + hidden labels JSON.

Usage:
  python evals/scripts/convert_who_and_when.py \
    --input-dir evals/benchmarks/who_and_when/sample_raw \
    --out-traces evals/benchmarks/who_and_when/converted_traces.json \
    --out-labels evals/benchmarks/who_and_when/converted_labels.json
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
from typing import Any


def infer_span_type(idx: int, role: str, actor: str, content: str) -> str:
    r = role.strip().lower()
    a = actor.strip().lower()
    c = content.lower()
    if idx == 0 and (r in ("human", "user") or a in ("human", "user")):
        return "user_message"
    if (
        r == "tool"
        or any(k in a for k in ("surfer", "terminal", "executor", "browser", "python", "coder"))
        or any(k in c for k in ("traceback (most recent call last)", "exit code", "http 40"))
    ):
        return "tool_call"
    if any(k in a for k in ("verifier", "policy", "guard")):
        return "policy_check"
    return "llm_plan"


def convert_record(rec: dict[str, Any], fallback_id: str) -> tuple[dict[str, Any], dict[str, Any]]:
    qid = str(rec.get("question_ID") or fallback_id).strip()
    trace_id = f"ww_{qid}"
    steps = []
    for idx, turn in enumerate(rec.get("history", [])):
        role = str(turn.get("role", ""))
        actor = str(turn.get("name") or role or "agent").strip()
        content = str(turn.get("content", ""))
        span_type = infer_span_type(idx, role, actor, content)
        payload: dict[str, Any] = {"role": role, "actor": actor, "content": content}
        if span_type in ("tool_call", "write_op"):
            payload["tool_name"] = actor
        steps.append(
            {
                "trace_id": trace_id,
                "step_seq": idx + 1,
                "span_type": span_type,
                "name": actor,
                "payload": payload,
                "param_sources": {},
            }
        )

    trace = {
        "trace_id": trace_id,
        "agent_id": "who_and_when",
        "case_label": "blind",
        "initial_snapshot": {"question_id": qid, "question": rec.get("question", "")},
        "status": "COMPLETED",
        "verdict": "PENDING",
        "steps": steps,
    }

    is_ok = bool(rec.get("is_correct") or rec.get("is_corrected"))
    raw_step = rec.get("mistake_step")
    expected_step = None
    is_faulty = False
    if not is_ok and raw_step not in (None, "", "-1", -1):
        try:
            n = int(str(raw_step).strip())
            if n >= 0:
                is_faulty = True
                expected_step = n + 1  # 0-based -> 1-based step_seq
        except ValueError:
            pass

    mistake_agent = str(rec.get("mistake_agent") or "").strip()
    label = {
        "trace_id": trace_id,
        "is_faulty": is_faulty,
        "fault_type": f"who_and_when:{mistake_agent}" if (is_faulty and mistake_agent) else ("who_and_when:failure" if is_faulty else "normal"),
        "expected_first_deviation_step": expected_step,
        "notes": str(rec.get("mistake_reason") or ""),
    }
    return trace, label


def main() -> None:
    parser = argparse.ArgumentParser(description="Convert Who&When JSON records to AgentLens traces + hidden labels.")
    parser.add_argument("--input-dir", required=True, type=Path)
    parser.add_argument("--out-traces", required=True, type=Path)
    parser.add_argument("--out-labels", required=True, type=Path)
    args = parser.parse_args()

    traces: list[dict[str, Any]] = []
    labels: list[dict[str, Any]] = []

    for path in sorted(args.input_dir.glob("*.json")):
        data = json.loads(path.read_text(encoding="utf-8"))
        records = data if isinstance(data, list) else [data]
        for i, rec in enumerate(records):
            tr, lbl = convert_record(rec, f"{path.stem}_{i+1:03d}")
            traces.append(tr)
            labels.append(lbl)

    args.out_traces.parent.mkdir(parents=True, exist_ok=True)
    args.out_labels.parent.mkdir(parents=True, exist_ok=True)
    args.out_traces.write_text(json.dumps(traces, ensure_ascii=False, indent=2), encoding="utf-8")
    args.out_labels.write_text(json.dumps(labels, ensure_ascii=False, indent=2), encoding="utf-8")
    print(f"Converted {len(traces)} Who&When records -> {args.out_traces} & {args.out_labels}")


if __name__ == "__main__":
    main()
