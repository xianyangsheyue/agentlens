# Contributing to AgentLens

欢迎参与 **AgentLens** 的开发、规则扩展与基准评测！

## 开发环境要求

- Go `1.25+`
- Rust `1.85+`（Windows 无 Visual Studio MSVC 时，推荐 `rustup toolchain install stable-x86_64-pc-windows-gnullvm` + LLVM-MinGW）
- 可选：PostgreSQL 16 或 Docker

## 本地开发与验证流程

1. 克隆仓库并创建特性分支：
   ```bash
   git checkout -b feat/your-feature
   ```
2. 修改 Go 控制面或 Rust 规则引擎后，务必先跑通全部单测与全链路复现：
   - **Linux / macOS**：`make verify`
   - **Windows PowerShell**：`.\scripts\verify_all.ps1`
3. 编写规则或注入器时，必须同步补充：
   - Rust 正反例单测（`rules-engine/src/lib.rs`）
   - 对应的策略文档更新（`docs/policy-spec.md`）

## Commit 规范

建议使用 Conventional Commits，保持每个 commit 聚焦且有信息量：
- `feat: ...` 新功能或新审计规则
- `fix: ...` Bug 修复
- `perf: ...` 并发或吞吐性能优化
- `test: ...` 新增评测集或测试用例
- `docs: ...` 文档或接入示例更新

新手可以从 [docs/good-first-issues.md](docs/good-first-issues.md) 中挑选标注为 `good first issue` 的任务开始。
