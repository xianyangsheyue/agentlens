# Good First Issues 清单（可直接发布到 GitHub Issues）

以下是 6 个范围清晰、无需重构核心架构即可独立完成的入门任务，适合开源发布后吸引第一批外部贡献者：

1. **`[Good First Issue] Add AgentFault-500 JSON converter in internal/eval/`**
   - 参考 `internal/eval/who_and_when.go`，实现 AgentFault-500 公开故障轨迹到 AgentLens Trace + 隐藏标签的转换器，并补充单元测试。
2. **`[Good First Issue] Support custom YAML/JSON policy thresholds for POL-003`**
   - 允许通过配置文件自定义单笔退款金额绝对上限（如 `max_single_refund = 5000.0`），并在 Rust `RefundAmountLimitRule` 中生效。
3. **`[Good First Issue] Add duplicate refund detection rule (POL-006)`**
   - 在 `rules-engine/src/policy.rs` 新增规则：同一 `order_id` 若在 `initial_snapshot.refunds` 或前序 `write_op` 中已完成退款，再次发起 `refund_order` 时直接 `BLOCK`。
4. **`[Good First Issue] Add LangChain / OpenAI Agents SDK Python middleware example`**
   - 在 `examples/third-party-agent/` 下新增使用 LangChain `@tool` 经由 `agentlens proxy` 转发工具调用并演示写前 403 拦截的完整示例。
5. **`[Good First Issue] Add Markdown/HTML diff report export for agentlens replay`**
   - 为 `agentlens replay` 增加 `--report-md replay_diff.md` 参数，输出人类易读的步骤对比表格与差异高亮。
6. **`[Good First Issue] Add PostgreSQL integration test suite behind AGENTLENS_PG_TEST_DSN`**
   - 为 `internal/store/postgres.go` 与 Rust `pg_sink.rs` 增加可选的真实 PostgreSQL 集成测试（仅在设置环境变量时触发，CI 中可挂 `postgres:16` service container 自动运行）。
