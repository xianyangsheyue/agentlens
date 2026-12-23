# Good First Issues 清单（领域无关，可直接发布到 GitHub Issues）

以下是 6 个**与退款靶子无关**、可直接围绕通用引擎与新领域落地的入门任务：

1. **`[Good First Issue] Add Cloud IAM privilege-escalation policy pack (policies/iam_guard.json)`**
   - 参考 [policies/deploy.json](file:///c:/Gemini/agentlens/policies/deploy.json)，编写云 IAM 变更审批策略包（禁止把低权限工单越权授予 `AdministratorAccess`，禁止跳过安全审批），并在 `rules-engine/src/lib.rs` 中补充正反例单测。
2. **`[Good First Issue] Add forbid_duplicate_write rule primitive to PolicySpec`**
   - 在 `rules-engine/src/spec.rs` 和 `policy.rs` 新增通用的防重复写操作原语（同一 `entity_key` 若在 `initial_snapshot` 或前序 `write_op` 中已执行过写操作则拦截），同时适用于退款防重、转账防重与发布防重。
3. **`[Good First Issue] Add AgentFault-500 JSON converter in internal/eval/`**
   - 参考 `internal/eval/who_and_when.go`，实现 AgentFault-500 公开故障轨迹到 AgentLens Trace + 隐藏标签的盲测转换器与单元测试。
4. **`[Good First Issue] Add OpenTelemetry GenAI (OTLP) trace importer`**
   - 将 Langfuse / Arize Phoenix / OpenLLMetry 导出的 OTLP JSON Trace 转换为 AgentLens `Trace` 结构，接入 `agentlens audit --trace-file`。
5. **`[Good First Issue] Add SQL read-only / destructive-DDL guardrail policy pack + Python example`**
   - 新增 `regex_forbid` 规则原语与 `policies/sql_guard.json`（拦截未经审批的 `DROP`/`DELETE`/`TRUNCATE` 写操作），并参考 [examples/devops-deploy-agent/demo.py](file:///c:/Gemini/agentlens/examples/devops-deploy-agent/demo.py) 提供接入示例。
6. **`[Good First Issue] Add concurrent PostgreSQL batch writer pool in rules-engine/src/pg_sink.rs`**
   - 在实测真库压测中（[evals/results/pg_concurrent_bench.json](file:///c:/Gemini/agentlens/evals/results/pg_concurrent_bench.json)），单 `sqlx` 消费者写入成为瓶颈；通过可配置的多 writer 协程或批量 `UNNEST` 写入提升真库吞吐，同时保持 `out_of_order_steps == 0`。
