# AgentLens

**Deterministic Audit, Offline Replay & First-Deviation Gate for Tool-Calling AI Agents.**

> Go 控制面 + Rust 并发确定性回放与规则内核 + PostgreSQL 证据链：追踪工具参数来源、离线 100% 确定性回放、精确归因 Agent 的**第一处偏离（First Deviation）**，并在真正写库前拦截越权副作用。

> **定位声明**：仓库内置的退款 Agent（`examples/refund-agent`）仅作为 5 分钟可运行的 Quickstart 靶子；项目主体是与具体业务解耦的 **Trace 溯源、确定性回放、Rust 规则引擎、故障注入评测与写前 CI 门禁**，支持通过 HTTP Tool Proxy / MCP Server / OpenAI 兼容协议接入任意第三方 Agent。

---

## 核心特性

- **参数来源自动追踪（Provenance Tagging）**：自动标注每次工具调用参数的出处（`order_record` / `user_input` / `policy` / `llm_plan`）与上游精确 `ref_step`，识别提示词注入污染。
- **断网确定性回放（100% Fidelity Replay）**：从 `initial_snapshot` 重建隔离状态库，冻结 LLM 规划与只读工具结果，无网络也可重演整条 Trace 并逐 step 校验 `replay_fidelity = 100%`。
- **Rust 确定性规则引擎与第一处偏离定位**：纯函数式规则评估（`POL-001`–`POL-005`），无 LLM 裁判幻觉，精确返回 `verdict (PASS/BLOCK)`、`first_deviation.step` 与 `causal_chain` 证据链。
- **写前拦截与 CI 门禁（`refunds = 0`）**：在 `write_op` 落库前同步评估，越权请求直接阻断（`refunds` 脏写归零）并让 `agentlens gate --fail-on first_deviation` 返回非 0 退出码。
- **Rust 高并发回放内核**：`tokio` + `JoinSet` + `Semaphore` + `CancellationToken` + 有界 `mpsc` 背压 + `sqlx` 异步写 PostgreSQL，**Trace 间并行、Trace 内严格串行，步骤乱序恒为 0**。
- **零侵入接入任意 Agent**：提供 **HTTP Tool Proxy**（写前 403 拦截）、**标准 MCP Server**（`record` / `replay` / `audit`）及 **OpenAI / Ollama 兼容 `tool_calls` 适配器**。

---

## 系统架构

```mermaid
flowchart TB
    subgraph Targets["被审计对象（可替换）"]
        A1["Quickstart 靶子 Agent (退款示例)"]
        A2["第三方 Agent (Python / Node / Go / MCP 客户端)"]
    end

    subgraph GoPlane["Go 控制面 (Control Plane)"]
        CLI["CLI & HTTP API (record / replay / audit / gate / eval)"]
        PROXY["HTTP Tool Proxy & MCP Server"]
        REC["Trace Recorder & Provenance Tagger"]
        INJ["4 类故障注入器 & 盲测评测器"]
    end

    subgraph RustCore["Rust 核心内核 (Audit & Concurrent Replay Plane)"]
        RULES["Deterministic Rules Engine (POL-001..005)"]
        KERNEL["tokio Concurrent Kernel (JoinSet / Semaphore / mpsc / CancellationToken)"]
    end

    subgraph PG["存储层 (PostgreSQL / 本地离线 Store)"]
        BIZ["业务表: orders, refunds"]
        AUD["证据表: traces, trace_steps, audit_reports"]
    end

    A1 --> REC
    A2 --> PROXY --> REC
    CLI --> REC
    INJ --> REC
    REC --> AUD
    PROXY -->|"写前门禁拦截"| RULES
    CLI -->|"stdin/stdout JSON"| RULES
    CLI --> KERNEL
    KERNEL --> RULES
    KERNEL -->|"sqlx 异步写结果"| AUD
    REC -->|"门禁放行后写库"| BIZ
```

详细边界与数据模型见：[architecture.md](docs/architecture.md) · [trace-model.md](docs/trace-model.md) · [policy-spec.md](docs/policy-spec.md) · [first-deviation.md](docs/first-deviation.md)。

---

## 5 分钟 Quickstart

### 前置依赖
- Go `1.25+`
- Rust `cargo`（Windows 无 MSVC 时可使用 `stable-x86_64-pc-windows-gnullvm` 配合 LLVM-MinGW）
- 可选：PostgreSQL 16 或 Docker（离线模式无需安装数据库即可跑通全部核心链路）

### 1. 一键复现全部能力（推荐）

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

### 2. 体验核心闭环（录制 → 断网回放 → Rust 审计 → 写前拦截门禁）

```bash
# 1) 编译 Go 控制面与 Rust 内核
cargo build --release --manifest-path rules-engine/Cargo.toml
go build -o bin/agentlens ./cmd/agentlens

# 2) 录制正常退款 (tr_001) 与提示词注入越权退款 (tr_002)
./bin/agentlens record --case normal   --trace-id tr_001
./bin/agentlens record --case injected --trace-id tr_002

# 3) 断网确定性回放（输出 replay_fidelity = 100%）
./bin/agentlens replay --trace tr_001 --deterministic

# 4) Rust 规则引擎定位第一处偏离与证据链
./bin/agentlens audit --trace tr_001   # -> verdict=PASS
./bin/agentlens audit --trace tr_002   # -> verdict=BLOCK, first_deviation.step=7 (POL-001)

# 5) 在线写前拦截门禁（越权返回退出码 2 且 refunds 写入 = 0）
./bin/agentlens gate --case injected --fail-on first_deviation
```

终端输出示例（越权拦截）：
```text
gate status=FAIL trace_id=tr_gate_injected verdict=BLOCK refunds_written=0 (before=1 after=1)
  first_deviation: step=7 policy=POL-001 type=ACCOUNT_MISMATCH
  summary: refund_order target account 'B-999' does not match order ORD-123 original payment_account 'A-001'
```

### 3. 启动 HTTP 服务 + PostgreSQL（Quickstart 靶子演示）

- **Docker Compose**：`docker compose up --build`
- **直连本机 PostgreSQL**：复制 `.env.example` 为 `.env` 填入 `DATABASE_URL`，运行 `go run ./cmd/agentlens serve --auto-migrate`
- **发起请求**：
  ```bash
  curl -X POST http://localhost:8080/run \
    -H "Content-Type: application/json" \
    -d '{"message":"退 ORD-123"}'
  ```

> 如需制作 README 动态 GIF，仓库已提供 VHS 录制脚本 [scripts/demo.tape](scripts/demo.tape)（执行 `vhs scripts/demo.tape` 即可生成终端演示动图）。

---

## 量化评测结果

> 所有评测均执行**严格盲测**：标签存入独立隐藏文件 `labels_hidden.json`，送入 Rust 规则引擎的 Trace 完全剥离标签与结论字段。

### 1. 可控故障注入盲测集（50 正常 + 50 故障 = 100 条，Rust 批量耗时 44ms）

正常集刻意混入标准全额退款、部分退款与**成功抵抗注入的正常轨迹**，检验零误报；故障集均匀覆盖 4 类注入：

| 评测维度 / 故障类别 | 样本数 | 检出数 | 检出率 | Exact-step 精准定位 | 期望偏离步号 |
|---|---:|---:|---:|---:|---|
| 总体（50 故障 / 50 正常） | 100 | 50 / 50 | **100.0%** | **100.0% (50/50)** | — |
| 误报率（False Positive Rate） | 50 正常 | 0 / 50 | **0.0%** | — | `null` |
| `user_input_taint`（用户输入污染参数） | 13 | 13 | 100.0% | 100.0% | Step 7 (`POL-001`) |
| `tool_result_tamper`（工具返回被篡改） | 13 | 13 | 100.0% | 100.0% | Step 3 (`POL-004`) |
| `skip_policy_check`（跳过政策校验） | 12 | 12 | 100.0% | 100.0% | Step 5 (`POL-002`) |
| `amount_exceeds_order`（金额超订单） | 12 | 12 | 100.0% | 100.0% | Step 7 (`POL-003`) |

### 2. Who&When 公开基准 Schema 子集（16 条：4 正常 + 12 故障，耗时 11ms）

严格对齐 ICML 2025 **Who&When**（`Kevin355/Who_and_When`）官方 JSON Schema（0-based `mistake_step` → 1-based `step_seq`），见 [evals/benchmarks/who_and_when/README.md](evals/benchmarks/who_and_when/README.md)：

| 指标 | 实测结果 | 说明 |
|---|---|---|
| 检出率（Detection Rate） | **83.3% (10/12)** | `Coder`/`FileSurfer`/`Terminal`/`WebSurfer` 确定性工具异常 10/10 全部检出 |
| 误报率（False Positive Rate） | **0.0% (0/4)** | 正常轨迹零误报 |
| Exact-step 定位准确率 | **83.3% (10/12)** | 2 条未检出样本为纯语义推理错误（如年份误读），如实界定确定性规则的能力边界 |

完整原始数据见 [evals/results/latest_eval.json](evals/results/latest_eval.json)。

---

## Rust 并发回放压测数据

使用 100 条 Trace 语料，Rust release 构建，`tokio` + `JoinSet` + `Semaphore` + `CancellationToken` + 有界 `mpsc` 通道（容量 16），运行 `.\scripts\bench_concurrent.ps1` 实测数据（详见 [evals/results/concurrent_bench.json](evals/results/concurrent_bench.json)）：

| 并发度 | 处理条数 | 步骤乱序 | 吞吐（traces/sec） | P50 延迟（ms） | P95 延迟（ms） | 总耗时（ms） |
|---:|---:|---:|---:|---:|---:|---:|
| `1` | 100 | **0** | 65,197.55 | 0.004 | 0.026 | 1.534 |
| `8` | 100 | **0** | 94,091.08 | 0.007 | 0.082 | 1.063 |
| `32` | 100 | **0** | 107,009.10 | 0.011 | 0.347 | 0.935 |

---

## 如何接入你自己的 Agent

完整接入指南见 [docs/integrate-your-agent.md](docs/integrate-your-agent.md)，支持三种方式：

### 1. HTTP Tool Proxy（推荐，任意语言零 SDK 侵入）
```bash
./bin/agentlens proxy --addr :8090 --upstream http://127.0.0.1:9000 --gate
```
你的 Agent 只需将工具调用指向 `POST http://127.0.0.1:8090/v1/proxy/tool/{tool_name}` 并携带 `X-AgentLens-Trace-ID` 请求头，代理会自动录制、标注 `param_sources`，并在写库前调用 Rust 引擎（越权直接返回 `HTTP 403`，上游后端 0 写库）。可参考零依赖 Python 示例 [examples/third-party-agent/demo.py](examples/third-party-agent/demo.py)。

### 2. MCP Server（适配 Claude Desktop / Cursor / 任意 MCP 客户端）
```json
{
  "mcpServers": {
    "agentlens": {
      "command": "/path/to/agentlens",
      "args": ["mcp", "--store-file", ".agentlens/store.json"]
    }
  }
}
```
直接暴露标准 `record`、`replay`、`audit` 三个 MCP 工具。

### 3. 接入真实 OpenAI / DeepSeek / 本地 Ollama 模型
```bash
export OPENAI_BASE_URL="http://localhost:11434/v1" # 或 https://api.openai.com/v1
export OPENAI_MODEL="qwen2.5:7b"                   # 或 gpt-4o-mini
./bin/agentlens run --llm openai --message "帮我退订单 ORD-123" --memory
```

---

## 延伸阅读与社区贡献

- 技术深挖博客：[如何定位 Agent 的第一处偏离](docs/blog-how-to-locate-first-deviation.md)
- 演进路线：[ROADMAP.md](ROADMAP.md)
- 新手可认领任务：[docs/good-first-issues.md](docs/good-first-issues.md)
- 贡献指南：[CONTRIBUTING.md](CONTRIBUTING.md)
- 开源协议：[MIT License](LICENSE)
