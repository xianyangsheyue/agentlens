# AgentLens 系统架构设计

> **阶段 0 产出**：定义系统边界、组件职责与核心数据流。本阶段不写业务代码，先冻结接口与边界。

## 1. 项目定位与三条红线

AgentLens 是一个面向工具调用型 Agent 的**审计、确定性回放与故障评测引擎**。

为避免把项目做成“只能自己跑的假业务”，设计严格遵循三条红线：

1. **退款 Agent 只是 Quickstart 靶子**：`examples/refund-agent` 仅用于 5 分钟跑通闭环与演示；项目主体是与具体业务解耦的 Trace 采集、确定性回放、规则引擎与评测体系。
2. **评测不只依赖手写样例**：核心验证覆盖“公开故障轨迹基准子集（如 AgentFault-500 / Who&When）+ 可控故障注入器”，保证数据具备说服力。
3. **能力全部可量化验收**：回放保真度（`replay_fidelity`）、检出率/误报率/Exact-step 定位准确率、门禁拦截（脏写 = 0）、并发无乱序与吞吐/P95 延迟均有脚本输出量化指标。

---

## 2. 总体架构图

系统采用 **Go 控制面 + Rust 回放与规则内核 + PostgreSQL 证据存储** 的三层架构：

```mermaid
flowchart TB
    subgraph Target["被审计对象（可替换）"]
        A1["靶子 Agent (Quickstart 退款示例)"]
        A2["第三方 Agent (经 HTTP Proxy / MCP 接入)"]
    end

    subgraph GoPlane["Go 控制面 (Control Plane)"]
        API["HTTP API & CLI (record / replay / gate / eval)"]
        REC["Trace Recorder & Param Source Tagger"]
        INJ["Fault Injector (故障注入器)"]
        ORCH["Replay & Gate Orchestrator"]
    end

    subgraph RustCore["Rust 核心引擎 (Data & Audit Plane)"]
        RULES["Rules Engine (确定性策略评估 & 第一处偏离定位)"]
        KERNEL["Concurrent Replay Kernel (tokio / JoinSet / Semaphore / mpsc)"]
    end

    subgraph PG["PostgreSQL (状态与证据存储)"]
        BIZ["业务表: orders, refunds"]
        AUD["审计表: traces, trace_steps, audit_reports"]
    end

    A1 -->|"tool-calling loop"| REC
    A2 -->|"HTTP Proxy / MCP"| REC
    API --> REC
    API --> INJ
    INJ -->|"注入污染/篡改/跳过校验"| REC
    REC -->|"写入原始轨迹与快照"| AUD
    REC -->|"正常写库(门禁放行后)"| BIZ

    ORCH -->|"读取 Trace & 初始快照"| AUD
    ORCH -->|"下发 Trace JSON / 批任务"| RULES
    ORCH -->|"批量并发回放任务"| KERNEL
    KERNEL -->|"逐 step 调用规则判定"| RULES
    KERNEL -->|"sqlx 异步写回放与审计结果"| AUD
    RULES -->|"返回 verdict + first_deviation + evidence"| ORCH
    ORCH -->|"CI Gate 退出码 (0=PASS / 非0=BLOCK)"| API
```

---

## 3. 分层职责边界

| 层级 | 技术栈 | 核心职责 | 明确不做什么 |
|---|---|---|---|
| **被审计对象** | 任意语言 / 框架 | 发起自然语言推理与工具调用；通过 SDK、HTTP Proxy 或 MCP 接入 | 不内置审计判定逻辑，不负责存储证据链 |
| **控制面** | **Go** | CLI/HTTP 入口、Trace 录制与参数来源标注、故障注入、评测流水线、CI Gate 退出码控制、外部 Agent 接入代理 | 不做重型并发回放调度；不写脆弱的正则式业务规则硬编码 |
| **审计与回放内核** | **Rust** | 确定性规则引擎、第一处偏离（First Deviation）定位、证据链构造、基于 `tokio` 的高并发回放引擎（trace 间并行、trace 内串行、有界队列背压） | 不直接对外暴露复杂业务工作流，不依赖在线 LLM API |
| **持久化层** | **PostgreSQL** | 存储业务快照（`orders`、`refunds`）与不可变审计证据链（`traces`、`trace_steps`、`audit_reports`），利用 `JSONB` 支撑灵活 payload 与查询 | 不承担策略判定逻辑（避免把审计规则藏进存储过程） |

---

## 4. 核心数据流

### 4.1 录制与写前拦截流（Online Record & Gate）

1. 用户请求进入 Agent（或经由 Proxy/MCP 转发）。
2. Go `Trace Recorder` 在开始时保存业务初始状态快照（`initial_snapshot`），随后按 `step_seq` 严格递增记录每一步（`user_message`、`llm_plan`、`tool_call`、`policy_check`、`write_op`）。
3. 当到达 `write_op`（例如 `refund_order`）时，先标注 `param_sources`，并在真正执行写库**之前**触发 Rust 规则引擎评估：
   - 返回 `PASS`：放行写库，记录 `db_effect`，`refunds` 表 +1。
   - 返回 `BLOCK`：拦截写库，记录 `blocked_by_gate: true`，产出 `first_deviation` 与证据链，`refunds` 表写入为 **0**。

### 4.2 断网确定性回放流（Offline Deterministic Replay）

1. 从 PostgreSQL 读取目标 `trace_id` 的完整 `trace_steps` 与 `initial_snapshot`。
2. 恢复隔离的初始状态（不连接外部 LLM，也不重新请求外部依赖）。
3. 严格按 `step_seq = 1, 2, ..., N` 重放：所有 `llm_plan` 与 `tool_call` 响应从冻结的 trace payload 读取。
4. 校验回放输出的步骤序列、工具参数与写库结论是否与原 trace 100% 一致（`replay_fidelity = 100%`），并重新过一遍 Rust 规则引擎验证策略升级或回归效果。

### 4.3 批量故障评测与并发回放流（Eval & Concurrent Kernel）

1. Go `Fault Injector` 或公开数据集转换脚本生成批量带隐藏标签的轨迹（正常 + 故障）。
2. Rust 并发内核通过 `tokio` + `Semaphore` 控制并发度、`JoinSet` 管理任务、`CancellationToken` 处理优雅取消、`mpsc` 有界通道实施背压：
   - **Trace 间并行**：多条 trace 同时评估/回放。
   - **Trace 内串行**：单条 trace 严格按 `step_seq` 顺序推进，保证**步骤乱序 = 0**。
3. 通过 `sqlx` 异步将结果写入 PostgreSQL，并汇总检出率、误报率、Exact-step 定位准确率与吞吐/P95 指标。

---

## 5. Go 与 Rust 集成边界演进

为保证前期快速迭代、后期具备系统级并发性能，Go 与 Rust 的集成按两阶段演进：

- **阶段 4（规则引擎独立）**：Go 通过本地子进程（stdin/stdout JSON 协议）或本地轻量 HTTP 调用 `rules-engine` 二进制，输入标准 Trace JSON，输出标准 AuditResult JSON。协议无状态、易单测、跨平台无 CGO 坑。
- **阶段 6（并发回放内核）**：Rust 内核扩展 `replay-batch` 子命令，直接通过 `sqlx` 连接 PostgreSQL 批量拉取 trace 并并发执行，Go CLI 作为控制面负责编排、门禁退出码与汇总报表。

---

## 6. 目录结构与阶段映射

```text
agentlens/
  docs/                   # 阶段 0：架构、Trace 模型、策略规范、第一处偏离定义
  cmd/agentlens/          # 阶段 1/3/6：Go CLI 入口 (run / record / replay / gate / eval)
  internal/api/           # 阶段 1/7：Go HTTP API & 第三方 Agent 接入代理
  internal/agent/         # 阶段 1：极简靶子 Agent (tool-calling loop)
  internal/trace/         # 阶段 1/2：Trace 采集与参数来源追踪
  internal/injector/      # 阶段 5：故障注入器
  migrations/             # 阶段 1：PostgreSQL Schema
  rules-engine/           # 阶段 4/6：Rust 规则引擎与并发回放内核
  evals/                  # 阶段 5：评测集、公开基准转换脚本与指标报告
  examples/refund-agent/  # 阶段 1：Quickstart 退款示例与种子数据
  docker-compose.yml      # 阶段 1：一键环境编排（同时支持直连本地 PostgreSQL）
  Makefile                # 全阶段统一验收入口 (make verify / make eval)
```
