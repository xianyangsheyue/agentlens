# AgentLens Roadmap

## 已完成（v0.1 – v0.8）

- [x] **阶段 0：边界与数据模型**：冻结架构图、Trace 模型（5 类 `span_type` + `param_sources`）、`POL-001` 规范与第一处偏离形式化定义。
- [x] **阶段 1：控制面骨架与 Quickstart 靶子**：Go 控制面 CLI/API、91 行工具调用循环、PostgreSQL 四表 Schema 与 2 条种子订单。
- [x] **阶段 2：参数来源自动追踪**：`ProvenanceTagger` 自动区分 `order_record` / `user_input` / `policy` / `llm_plan`，兼容中英文混排词边界。
- [x] **阶段 3：断网确定性回放**：`initial_snapshot` 隔离状态重建 + 冻结 LLM/工具桩，输出 `replay_fidelity = 100%`。
- [x] **阶段 4：Rust 确定性规则引擎**：独立 `rules-engine` crate，实现 `PolicyRule` Trait 与 `POL-001` 第一处偏离定位，Go 经无状态进程协议调用。
- [x] **阶段 5：故障注入与盲测评测**：Go 4 类故障注入器、50 正常 + 50 故障盲测集（检出 100%、误报 0%、Exact-step 100%）、Who&When 公开基准转换脚本与评测。
- [x] **阶段 6：写前 CI 门禁与 Rust 并发内核**：`GatedToolRunner` + `agentlens gate`（越权写库 = 0 + 非 0 退出码）、GitHub Actions 流水线、`tokio`/`JoinSet`/`Semaphore`/`CancellationToken`/`mpsc`/`sqlx` 并发回放与 1/8/32 压测（乱序 = 0）。
- [x] **阶段 7：第三方 Agent 通用接入**：HTTP Tool Proxy 写前 403 拦截、标准 MCP Server（`record`/`replay`/`audit`）、OpenAI/Ollama 兼容真实 LLM 适配与 Python 接入示例。
- [x] **阶段 8：发布与开源治理**：展示级 README、技术博客、Issue/PR 模板、`good first issues` 与全链路一键复现脚本。

## 下一阶段规划（v0.9 – v1.0）

- [ ] **声明式策略 DSL（YAML / CEL / OPA Rego）**：允许业务方在不重新编译 Rust 内核的前提下热加载自定义写前规则。
- [ ] **OpenTelemetry GenAI Semantic Conventions 导入器**：直接消费 Langfuse / Arize Phoenix / OpenLLMetry 导出的 OTLP Trace。
- [ ] **真实大规模 Who&When + AgentFault-500 全量评测榜单**：结合确定性规则层（高置信写前拦截）+ 可选语义评审层（离线诊断）做分层评测对比。
- [ ] **Web Trace Timeline UI**：可视化展示 `Step 1 污染源 → Step 3 事实锚点 → Step 7 第一处偏离` 的因果高亮视图与回放 Diff。
- [ ] **gRPC / Unix Domain Socket 长连接模式**：为高 QPS 在线代理门禁消除每请求子进程启动开销。
