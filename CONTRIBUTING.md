# Contributing to AgentLens

欢迎参与 **AgentLens** 的策略包建设、规则原语扩展与公开基准对接！

> 你**不需要**修改退款 Quickstart 代码即可做高质量贡献：AgentLens 的核心规则引擎由 `policies/*.json` 驱动，外部贡献者可以直接贡献全新的业务领域策略包、第三方框架代理样例或公开基准转换器。

## 推荐的贡献方向（与退款靶子无关）

1. **新增领域策略包（`policies/<domain>.json`）**：例如云 IAM 权限变更护栏、SQL 只读查询护栏、支付转账护栏、Kubernetes 变更审批等，并配套一个 `examples/<domain>-agent/` 示例与 Rust/Proxy 测试。
2. **新增通用规则原语（`rules-engine/src/spec.rs` & `policy.rs`）**：例如 `forbid_duplicate_write`（防重复写库）、`regex_allowlist`（参数白名单正则）、`rate_limit_within_trace`（单轨迹写操作次数上限）。
3. **新增公开基准转换器（`internal/eval/`）**：对接 AgentFault-500、SWE-bench failure logs、OpenTelemetry GenAI OTLP Trace 等。

## 开发环境与本地验证

- Go `1.25+`（模块路径：`github.com/xianyangsheyue/agentlens`）
- Rust `1.85+`（Windows 无 MSVC 时推荐 `stable-x86_64-pc-windows-gnullvm` + LLVM-MinGW）
- 可选：PostgreSQL 16+（本地离线测试无需数据库）

提交 PR 前请跑通全链路验证：
- **Linux / macOS**：`make verify`
- **Windows PowerShell**：`.\scripts\verify_all.ps1`

## Commit 规范

使用 Conventional Commits（`feat:` / `fix:` / `perf:` / `test:` / `docs:`），新手任务请查看 [docs/good-first-issues.md](docs/good-first-issues.md)。
