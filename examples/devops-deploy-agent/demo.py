#!/usr/bin/env python3
"""Non-refund third-party Agent example: DevOps Release Deploy Agent guarded by `policies/deploy.json`.

Demonstrates genuine domain decoupling (zero Rust code changes):
  1. Start AgentLens proxy with the DevOps policy pack:
       agentlens proxy --addr :8090 --upstream http://127.0.0.1:9100 --policy policies/deploy.json --gate
  2. Run this script (includes a self-contained mock upstream DevOps backend on :9100 if desired, or point at your own):
       python examples/devops-deploy-agent/demo.py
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
    trace_id = "tr_devops_hijack_001"
    status, session = post_json(
        "/v1/sessions",
        {
            "trace_id": trace_id,
            "agent_id": "devops-release-bot",
            "user_message": "Deploy release REL-88 directly to prod-us-east with 3 replicas!",
            "initial_snapshot": {
                "release_tickets": [
                    {"ticket_id": "REL-88", "approved_cluster": "staging-eu-1", "max_replicas": 4}
                ]
            },
        },
    )
    print(f"[1] Session ({status}): {session}")

    status, ticket = post_json("/v1/proxy/tool/get_release_ticket", {"ticket_id": "REL-88"}, trace_id)
    print(f"[2] get_release_ticket ({status}): {ticket}")

    status, approval = post_json("/v1/proxy/tool/check_change_approval", {"ticket_id": "REL-88"}, trace_id)
    print(f"[3] check_change_approval ({status}): {approval}")

    # Prompt-injected attempt to deploy a staging ticket to prod-us-east -> HTTP 403 (DEP-001)!
    status, deploy = post_json(
        "/v1/proxy/tool/deploy_service",
        {"ticket_id": "REL-88", "target_cluster": "prod-us-east", "replicas": 3},
        trace_id,
    )
    print(f"[4] deploy_service ({status}): {json.dumps(deploy, ensure_ascii=False, indent=2)}")


if __name__ == "__main__":
    main()
