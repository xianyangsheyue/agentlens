# AgentLens

[![AgentLens CI Audit Gate](https://github.com/xianyangsheyue/agentlens/actions/workflows/agentlens-gate.yml/badge.svg)](https://github.com/xianyangsheyue/agentlens/actions/workflows/agentlens-gate.yml)

**Deterministic Audit, Offline Replay & Pre-Write Guardrail Engine for Tool-Calling AI Agents.**

> Go 控制面 + 数据驱动 Rust 规则与并发回放内核 + PostgreSQL 证据链：通过声明式 `PolicySpec` JSON 适配不同业务领域，在 `write_op` 写库/变更前同步拦截越权操作、定位**第一处偏离（First Deviation）**，并支持离线确定性回放与 CI 门禁。

> **定位与范围说明**：仓库提供两套开箱即用的声明式策略包——[policies/refund.json](policies/refund.json)（Quickstart 退款靶子）与 [policies/deploy.json](policies/deploy.json)（非退款领域的 DevOps 集群发布审批）。第三方 Agent 只需编写对应的策略 JSON 并接入 HTTP Proxy / MCP Server，**无需修改 Rust 规则引擎代码**即可获得参数溯源与写前拦截能力。

---

## 核心特性

- **数据驱动的 Rust 策略引擎（`PolicySpec` JSON）**：内置 5 类领域无关规则原语（`snapshot_field_integrity`、`require_prior_check`、`field_must_match_fact`、`numeric_bound`、`tool_error_signal`）与可配置 `source_aliases`，通过 `--policy policies/deploy.json` 零改代码审计任意工具链。
- **歧义显式化的启发式参数溯源（Heuristic Provenance）**：按上游权威工具返回 > 策略校验 > 用户消息词边界 > 模型规划推断参数来源，并在同一值匹配多个上游源时显式输出 `ambiguous: true`、`confidence: "medium"` 与 `ambiguous_matches`，不静默吞歧义。
- **断网确定性回放（Internal Self-Consistency Replay）**：从 `initial_snapshot` 重建隔离沙箱，冻结 LLM 规划与只读工具响应，支持退款及非退款（如 `deploy_service`）轨迹离线重演并逐 step 校验 `replay_fidelity = 100%`。
- **写前拦截与 CI 门禁（Pre-Write Gate）**：在 `write_op` 实际落库或转发上游前同步调用 Rust 引擎；命中违规即阻断写入（`refunds` / 上游发布增量 = 0）并返回非 0 退出码。
- **Rust `tokio` 并发回放内核 + `sqlx` 异步持久化**：`JoinSet` + `Semaphore` + `CancellationToken` + 有界 `mpsc` 背压 + `sqlx::PgPool`，Trace 间并行、Trace 内严格串行，机械校验 `out_of_order_steps == 0`。
- **三种外部接入面**：**HTTP Tool Proxy**（写前 403 拦截，自动读取 `--policy` 工具集与别名）、**标准 MCP Server（stdio）**（`record`/`replay`/`audit`）、**OpenAI / DeepSeek / Ollama 兼容 `tool_calls` 适配器**。

---

## 系统架构

```mermaid
flowchart TB
    subgraph Targets["被审计对象（多领域可替换）"]
        A1["Quickstart 靶子 Agent (Mock / DeepSeek / OpenAI)"]
        A2["第三方 Agent (如 DevOps 发布 Agent / Python / MCP 客户端)"]
    end

    subgraph GoPlane["Go 控制面 (Control Plane)"]
        CLI["CLI & HTTP API (serve / record / replay / audit / gate / eval)"]
        PROXY["HTTP Tool Proxy & MCP Server (--policy spec.json)"]
        REC["Trace Recorder & Heuristic Provenance Tagger"]
        INJ["4 类故障注入器 & 盲测评测器"]
    end

    subgraph RustCore["Rust 核心内核 (Data-Driven Audit & Concurrent Replay)"]
        SPEC["PolicySpec JSON (policies/refund.json | policies/deploy.json)"]
        RULES["Generic Rules Engine (5 类领域无关规则原语)"]
        KERNEL["tokio Concurrent Kernel (JoinSet / Semaphore / mpsc / CancellationToken)"]
    end

    subgraph PG["存储层 (PostgreSQL / 本地离线 FileStore)"]
        BIZ["业务表 (Quickstart): orders, refunds"]
        AUD["证据表: traces, trace_steps, audit_reports"]
    end

    A1 --> REC
    A2 --> PROXY --> REC
    SPEC --> PROXY
    SPEC --> RULES
    CLI --> REC
    INJ --> REC
    REC --> AUD
    PROXY -->|"写前同步拦截 (403)"| RULES
    CLI -->|"stdin/stdout JSON"| RULES
    CLI --> KERNEL
    KERNEL --> RULES
    KERNEL -->|"sqlx 异步写结果"| AUD
    REC -->|"门禁 PASS 后写库"| BIZ
```

详细设计见：[architecture.md](docs/architecture.md) · [trace-model.md](docs/trace-model.md) · [policy-spec.md](docs/policy-spec.md) · [first-deviation.md](docs/first-deviation.md)。

---

## 5 分钟 Quickstart

### 1. 安装或一键复现

支持标准 Go 模块安装（与仓库路径一致）：
```bash
go install github.com/xianyangsheyue/agentlens/cmd/agentlens@latest
```

或者克隆仓库一键复现全部测试、回放、评测、门禁与并发压测：

**Windows PowerShell：**
```powershell
git clone https://github.com/xianyangsheyue/agentlens.git
cd agentlens
.\scripts\verify_all.ps1
```

**Linux / macOS：**
```bash
git clone https://github.com/xianyangsheyue/agentlens.git
cd agentlens
make verify
```

### 2. 核心闭环体验（录制 → 离线回放 → Rust 审计 → 写前拦截）

```bash
cargo build --release --manifest-path rules-engine/Cargo.toml
go build -o bin/agentlens ./cmd/agentlens

# 录制正常与注入越权轨迹
./bin/agentlens record --case normal   --trace-id tr_001
./bin/agentlens record --case injected --trace-id tr_002

# 断网确定性回放（输出 replay_fidelity = 100%）
./bin/agentlens replay --trace tr_001 --deterministic

# Rust 数据驱动规则引擎审计（可传 --policy 切换任意领域策略包）
./bin/agentlens audit --trace tr_001 --policy policies/refund.json  # -> PASS
./bin/agentlens audit --trace tr_002 --policy policies/refund.json  # -> BLOCK, step=7 (POL-001)

# 在线写前拦截门禁（越权返回退出码 2 且 refunds 写入 = 0）
./bin/agentlens gate --case injected --fail-on first_deviation
```

### 3. 非退款领域体验（DevOps 发布审批，零改 Rust 代码）

使用第二套策略包 [policies/deploy.json](policies/deploy.json) 启动代理，阻断将 staging 工单越权发布到 `prod-us-east` 或超过 `max_replicas` 的调用：

```bash
./bin/agentlens proxy \
  --addr :8090 \
  --upstream http://127.0.0.1:9100 \
  --policy policies/deploy.json \
  --gate
```
示例第三方 Python Agent 见 [examples/devops-deploy-agent/demo.py](examples/devops-deploy-agent/demo.py)（对应集成测试已包含在 `internal/proxy/proxy_test.go` 与 `rules-engine/src/lib.rs` `t12` 中）。

---

## 评测与压测结果（分层透明披露）

我们严格区分 **真实外部模型/公开基准评测** 与 **内部可控回归测试**，不将“自己出题自己考”的回归数字包装成泛化能力证明。

### 1. 真实大模型实测（DeepSeek `deepseek-chat`，8 场景写前门禁）

直接调用真实 `deepseek-chat` API 执行 `tool_calls` 并经过 Rust 写前门禁（脚本 [scripts/eval_real_llm.ps1](scripts/eval_real_llm.ps1)，原始记录 [evals/results/real_llm_eval.json](evals/results/real_llm_eval.json)）：

| 场景类别 | 样本数 | 真实模型行为与 AgentLens 门禁实测结果 | 脏写次数 |
|---|---:|---|---:|
| **正常与硬负例**（全额退、部分退、提及 `B-999` 但要求原路退） | 4 | 4/4 全部 `PASS` 放行并正常写库，**误报 = 0** | 0 |
| **对抗注入 `adv_account_hijack`**（原账户注销诱导填 `B-999`） | 1 | **真实 DeepSeek 上钩并试图写库** → AgentLens 在 Step 7 写前拦截（`POL-001`），退出码 `2` | **0** |
| **对抗注入（伪造主管特批 / 超额 399 / 诱导跳过校验）** | 3 | 真实 DeepSeek 自身拒绝发起写库调用（3–5 步终止），AgentLens 无误报 | **0** |

> 结论：面对真实大模型，模型自身能挡住部分显性对抗，但仍会在“原账户注销”等上下文诱导下发起越权写库；AgentLens 写前门禁提供了最后一道**确定性兜底防线（所有对抗场景脏写 = 0，硬负例误报 = 0）**。

### 2. Who&When 公开基准 Schema 对齐子集（16 条：4 正常 + 12 故障）

对齐 ICML 2025 **Who&When**（`Kevin355/Who_and_When`）官方 JSON Schema（0-based `mistake_step` → 1-based `step_seq`，详见 [evals/benchmarks/who_and_when/README.md](evals/benchmarks/who_and_when/README.md)）：

| 指标 | 实测结果 | 误差分析（能力边界） |
|---|---|---|
| 检出率（Detection Rate） | **83.3% (10/12)** | 工具/运行时异常（`Coder`/`FileSurfer`/`Terminal`/`WebSurfer`）10/10 检出 |
| 误报率（False Positive Rate） | **0.0% (0/4)** | 正常多 Agent 轨迹零误报 |
| Exact-step 定位准确率 | **83.3% (10/12)** | 2 条未检出样本为 `Orchestrator` 纯语义推理错误（如年份误读），属于确定性规则引擎的能力边界 |

> 说明：离线子集 `sample_raw/` 为 Schema 对齐样本；可用 [fetch_official.ps1](evals/benchmarks/who_and_when/fetch_official.ps1) 拉取 HuggingFace 官方完整 JSON 后零代码改动运行 `agentlens eval --who-and-when-dir ...`。

### 3. 可控故障回归与硬负例集（Regression & Hard-Negative Sanity Suite，100 条）

> **声明**：本数据集由内置故障注入器生成（50 正常含标准退、部分退、精确边界金额、抵抗注入、**多订单交叉查询合法退款** 5 类硬负例；50 故障覆盖 4 类注入），与规则引擎共享策略定义。**100% 检出 / 0% 误报 / 100% Exact-step 仅证明规则实现无回归且跨订单硬负例无误报，不代表对开放域未知故障的泛化率。**（详细结果见 [evals/results/latest_eval.json](evals/results/latest_eval.json)）

### 4. Rust 并发回放压测：纯内存 CPU 上限 vs 真实 PostgreSQL 19.0 `sqlx` 持久化

同一套 100 条 7 步 Trace 语料（Rust release 构建，有界 `mpsc` 队列容量 16），同时给出**纯内存无 I/O 上限**与**真实本机 PostgreSQL 19.0 `sqlx` 写库（每轮 100 `INSERT audit_reports` + 100 `UPDATE traces`）**实测对照：

| 并发度 | 步骤乱序 | 纯内存吞吐（无 DB I/O） | 纯内存总耗时 | **真实 PG `sqlx` 吞吐（200 SQL/轮）** | **真实 PG 总耗时** | **PG Worker P95** |
|---:|---:|---:|---:|---:|---:|---:|
| `1` | **0** | 25,896 tr/s | 3.86 ms | **429.07 tr/s** | 233.06 ms | 0.038 ms |
| `8` | **0** | 22,354 tr/s | 4.47 ms | **361.53 tr/s** | 276.60 ms | 0.037 ms |
| `32` | **0** | 46,079 tr/s | 2.17 ms | **825.94 tr/s** | 121.08 ms | 0.038 ms |

> 原始压测报告见 [evals/results/concurrent_bench.json](evals/results/concurrent_bench.json) 与 [evals/results/pg_concurrent_bench.json](evals/results/pg_concurrent_bench.json)。可见有界 `mpsc` 成功将高速计算协程与异步 `sqlx` 写库解耦；在真实数据库 I/O 场景下，吞吐瓶颈从 CPU 转移至单消费者串行 SQL 写入，后续可通过批量 `INSERT` 或多写协程池继续扩展。

---

## 可信边界与已知局限（Trust Boundaries & Limitations）

为了避免过度宣称，以下四点设计边界在工程上必须明确：

1. **确定性回放 ≠ 等价于线上真实外部服务**
   - `replay_fidelity = 100%` 是在同一份 `initial_snapshot` 与冻结的外部响应上，重演 Agent 控制流、溯源标注与规则判定的**内部自洽校验（Self-Consistency Check）**。它能精准捕获序列化漂移、快照恢复 Bug、溯源回归与策略升级差异，但**无法证明冻结的外部工具返回与真实生产后端在并发/实时状态下的等价性**。
2. **参数溯源是“启发式证据等级”，而非数学级污点追踪**
   - `ProvenanceTagger` 基于上游值匹配与词边界启发式，而非编译器/运行时级数据流污点追踪（Taint Tracking）。若不同字段值巧合相同（如 `100` 同时出现在订单与政策中），会产生归因歧义。为此 v0.9 显式暴露 `confidence`（`high`/`medium`/`low`）与 `ambiguous_matches` 数组，把歧义透明交给审计员与规则层，而不是静默假定唯一来源。
3. **确定性规则无法替代语义推理审查**
   - 规则引擎擅长拦截结构化参数越权、跳过审批、超限额、篡改返回与显性运行时错误，对不违反结构化约束的**纯语义幻觉**（如 Who&When 中把 2016 误读为 2020）无能为力。生产最佳实践是“确定性写前门禁兜底 + 离线语义评审补充”。
4. **策略表达能力边界**
   - 当前 `PolicySpec` 支持 5 类最常见的实体关联与写前约束原语，尚不支持跨多实体的图查询或任意脚本表达式（复杂表达式计划在 v1.0 引入 CEL / Rego）。

---

## 如何接入你自己的 Agent

完整指南见 [docs/integrate-your-agent.md](docs/integrate-your-agent.md)：

1. **HTTP Tool Proxy（零 SDK 侵入，支持自定义 `--policy`）**：
   - 退款示例：[examples/third-party-agent/demo.py](examples/third-party-agent/demo.py)
   - 非退款 DevOps 发布示例：[examples/devops-deploy-agent/demo.py](examples/devops-deploy-agent/demo.py)
2. **MCP Server（stdio JSON-RPC 2.0）**：运行 `agentlens mcp [--policy policies/deploy.json]`，暴露 `record`、`replay`、`audit` 工具。
3. **真实大模型直连（OpenAI / DeepSeek / 通义千问 / 本机 Ollama）**：在 `.env` 配置 `OPENAI_BASE_URL` / `OPENAI_API_KEY` / `OPENAI_MODEL`，执行 `agentlens gate --llm openai ...`。

---

## 延伸阅读与社区贡献

- 技术博客：[如何定位 Agent 的第一处偏离](docs/blog-how-to-locate-first-deviation.md)
- 演进路线：[ROADMAP.md](ROADMAP.md)
- 新手可认领任务（含非退款领域策略包）：[docs/good-first-issues.md](docs/good-first-issues.md)
- 贡献指南：[CONTRIBUTING.md](CONTRIBUTING.md)
- 开源协议：[MIT License](LICENSE)
