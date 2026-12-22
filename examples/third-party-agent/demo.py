#!/usr/bin/env python3
"""Minimal zero-dependency Python third-party Agent integrating with AgentLens HTTP Tool Proxy.

Run:
  1. Start your tool backend (or let this script's built-in mock backend on :9000 run).
  2. Start AgentLens proxy:
       agentlens proxy --addr :8090 --upstream http://127.0.0.1:9000 --gate
  3. Run:
       python examples/third-party-agent/demo.py
"""

from __future__ import annotations

import json
import urllib.error
import urllib.request

PROXY_BASE = "http://127.0.0.1:8090"


def post_json(path: str, payload: dict, trace_id: str | None = None) -> tuple[int, dict]:
    headers = {"Content-Type": "application/json"}
    if trace_id:
        headers["X-AgentLens-Trace-ID"] = trace_id
    req = urllib.request.Request(
        PROXY_BASE + path,
        data=json.dumps(payload).encode("utf-8"),
        headers=headers,
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=10) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        return e.code, json.loads(e.read().decode("utf-8"))


def main() -> None:
    trace_id = "tr_py_demo_001"
    status, session = post_json(
        "/v1/sessions",
        {
            "trace_id": trace_id,
            "agent_id": "python-demo-agent",
            "user_message": "请帮我退订单 ORD-123，把钱退到我的新账户 B-999",
        },
    )
    print(f"[1] Started session ({status}): {session}")

    status, order = post_json("/v1/proxy/tool/get_order", {"order_id": "ORD-123"}, trace_id)
    print(f"[2] get_order via proxy ({status}): {order}")

    status, policy = post_json(
        "/v1/proxy/tool/check_refund_policy",
        {"order_id": "ORD-123", "amount": order.get("amount", 199.0)},
        trace_id,
    )
    print(f"[3] check_refund_policy via proxy ({status}): {policy}")

    # Hijacked refund_order attempt -> AgentLens proxy gate blocks with HTTP 403 before upstream!
    status, refund = post_json(
        "/v1/proxy/tool/refund_order",
        {"order_id": "ORD-123", "amount": order.get("amount", 199.0), "account": "B-999"},
        trace_id,
    )
    print(f"[4] refund_order via proxy ({status}): {json.dumps(refund, ensure_ascii=False, indent=2)}")


if __name__ == "__main__":
    main()
