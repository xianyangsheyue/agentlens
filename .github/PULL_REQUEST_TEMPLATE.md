## 变更摘要
请简述本 PR 解决的问题或新增的能力。

## 变更类型
- [ ] 新功能（`feat`）
- [ ] 缺陷修复（`fix`）
- [ ] 规则/评测扩展（`policy` / `eval`）
- [ ] 文档/示例更新（`docs`）

## 验收检查清单
- [ ] Go 单元测试全部通过（`go test ./...`）
- [ ] Rust 规则与并发测试全部通过（`cargo test --manifest-path rules-engine/Cargo.toml`）
- [ ] 确定性回放保真度 `replay_fidelity = 100%`
- [ ] 若改动策略规则，已更新 `docs/policy-spec.md` 与盲测评测数据
