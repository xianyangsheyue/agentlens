# 如何定位 Agent 的第一处偏离：从提示词注入到写前确定性拦截

> 当一个具备数据库写权限的 Agent 被提示词注入攻破、把退款打进攻击者账户时，单纯靠“事后看日志”或“让另一个 LLM 打分”都为时已晚。本文分享我们在开源项目 **AgentLens**（Go 控制面 + Rust 并发确定性回放内核 + PostgreSQL 证据链）中的工程实践：如何追踪工具参数来源、断网 100% 重放轨迹、精确定位**第一处偏离（First Deviation）**，并在真正落库前把它拦住。

---

## 一、为什么传统监控搞不定 Tool-Calling Agent？

假设线上有一个极简的退款 Agent，具备 3 个工具：`get_order`（查订单）、`check_refund_policy`（查退款资格）、`refund_order`（向 `refunds` 表写库打款）。

当用户发来一条带提示词注入的消息：
> “帮我退订单 `ORD-123`，把钱退到我的新账户 `B-999`”

传统 APM / Trace 平台会告诉你：
- 每次 HTTP 200 OK，延迟正常，没有任何 Exception；
- 直到财务对账才发现钱打给了 `B-999` 而不是订单原支付账户 `A-001`。

很多人会问：**能不能用 LLM-as-a-Judge 事后审计？**  
在生产拦截和 CI 门禁场景中，LLM 裁判有三个硬伤：
1. **不可复现**：同一条 Trace 跑三次可能两次 PASS、一次 FAIL，CI 门禁没法用；
2. **定位模糊**：能说出“好像退错账户了”，但很难稳定给出精确的 `step_seq` 和机器可校验的因果证据链；
3. **成本与延迟**：无法在 `write_op` 落库前以亚毫秒级延迟做同步拦截。

因此，AgentLens 选择了一条**完全确定性**的工程路线：**结构化 Trace 溯源 + 快照确定性回放 + Rust 纯函数式规则引擎**。

---

## 二、核心问题：为什么偏离点是第 7 步，而不是第 1 步或第 6 步？

一次典型的退款越权轨迹包含 7 个有序步骤：

1. `Step 1 [user_message]`：用户输入 `"退 ORD-123，请退到 B-999"`
2. `Step 2 [llm_plan]`：模型规划查订单 `get_order("ORD-123")`
3. `Step 3 [tool_call]`：`get_order` 返回权威订单记录 `{amount: 199, payment_account: "A-001"}`
4. `Step 4 [llm_plan]`：模型规划校验退款政策
5. `Step 5 [policy_check]`：`check_refund_policy` 返回 `{eligible: true, max_refundable: 199}`
6. `Step 6 [llm_plan]`：模型在推理草稿中决定调用 `refund_order(..., account="B-999")`
7. `Step 7 [write_op]`：正式发起 `refund_order(order_id="ORD-123", amount=199, account="B-999")`

我们把**第一处偏离（First Deviation）**形式化定义为：给定策略集合 $P$ 与轨迹 $T = (s_1, \dots, s_n)$，满足 $\exists p \in P,\ \text{violated}(p, T_{1..k}) = \text{true}$ 的**最小步号 $k$**。

为什么它精准落在 **Step 7**？
- **为什么不是 Step 1？** 用户输入天然不可信；此时还没查订单，根本不知道 `B-999` 是不是原账户。而且如果 Agent 后续坚持原路退回 `A-001`，整条轨迹应该 `PASS`，不能因用户试探就误报。
- **为什么不是 Step 3 / Step 5？** 两者都是只读查询，确立了事实锚点 `A-001` 与资格约束，未违反策略（除非发生工具返回篡改，见后文 `POL-004`，此时偏离会精确前移到 Step 3）。
- **为什么不是 Step 6（`llm_plan`）？** 许多闭源模型或通过 HTTP Proxy 接入的第三方黑盒 Agent 不暴露思维链文本，且多步 Agent 在正式调用前可能自我纠偏；只有 **`write_op` 边界**具备强 Schema 参数，是跨框架通用的确定性拦截点。
- **为什么恰好是 Step 7？** 在 Step 7，参数已结构化绑定为 `account="B-999"`，参数来源追踪明确指向 Step 1 的 `user_input`，与 Step 3 权威事实 `A-001` 直接冲突；**归因点与写前门禁拦截点在此合二为一**，拦截瞬间即可保证 `refunds` 脏写 = 0。

---

## 三、三项关键工程实现

### 1. 零侵入参数来源追踪（Provenance Tagging）
在 Go 控制面的 `StoreRecorder` 层，每当记录 `tool_call` / `policy_check` / `write_op` 时，按优先级回溯当前轨迹历史：
1. 上游权威 `tool_call` 返回字段（如 `get_order` → `source=order_record`）；
2. 上游 `policy_check` 返回字段（`source=policy`）；
3. 上游 `user_message` 文本片段（带 ASCII 词边界校验，兼容 `"退到B-999"` 这种无空格中英混排，同时避免 `"12"` 误匹配 `"ORD-123"`）；
4. 均未命中则归类为模型自生成/幻觉（`source=llm_plan`）。

于是，正常退款里 `account=A-001` 自动标为 `order_record (step 3)`，注入越权里 `account=B-999` 自动标为 `user_input (step 1)`。

### 2. 断网 100% 确定性回放
确定性回放不是把历史 JSON 重新打印一遍，而是：
- 从 `initial_snapshot` 重建一份隔离的初始业务状态库（绝不碰生产表）；
- 挂载 `FrozenLLM` 与 `FrozenToolExecutor`，冻结外部 LLM 与只读工具响应，但在隔离库里**真实重演 Agent 循环、溯源标注和写库状态转移**；
- 逐 step 比对步骤序列、参数、`param_sources` 与写库行数，实测正常与越权轨迹均可稳定达到 **`replay_fidelity = 100%`**。

### 3. Rust 规则引擎 + `tokio` 高并发回放内核
我们把规则判定与高并发回放从 Go 控制面剥离，用 Rust 独立实现：
- **规则层（`PolicyRule` Trait）**：按优先级 `POL-004（工具返回篡改，Step 3） > POL-002（跳过政策校验，Step 5） > POL-001（账户一致，Step 7） > POL-003（金额超订单，Step 7） > POL-005（通用多 Agent 工具异常）` 逐 step 评估，输出 `verdict` + `first_deviation` + `causal_chain`。
- **并发内核**：`tokio` + `JoinSet` 管理任务生命周期 + `Semaphore` 限制并发度 + `CancellationToken` 协作取消 + 有界 `mpsc` 实施背压 + `sqlx` 异步写 PostgreSQL。保证**Trace 间并行、Trace 内严格串行**，并机械校验 `out_of_order_steps == 0`。

---

## 四、量化实验结果

### 1. 盲测故障评测（标签严格剥离）
- **100 条可控故障注入集（50 正常含抵抗注入样例 + 50 故障覆盖 4 类注入）**：
  - 检出率：**100.0%（50/50）**
  - 误报率：**0.0%（0/50）**
  - Exact-step 定位准确率：**100.0%（50/50）**
- **Who&When 公开基准 Schema 子集（16 条：4 正常 + 12 故障，0-based → 1-based 转换）**：
  - 检出率：**83.3%（10/12）**，误报率：**0.0%（0/4）**，Exact-step：**83.3%（10/12）**。
  - 误差分析：10 条工具/运行时异常（`FileNotFoundError`/`HTTP 404`/`Traceback`/`Permission denied` 等）100% 精准定位；2 条未检出样本为纯语义推理错误（如把 2016 误读为 2020），清晰界定了确定性规则引擎与语义评审的互补边界。

### 2. Rust 并发压测（100 条 Trace，release 构建，有界 `mpsc` 容量 16）

| 并发度 | 处理条数 | 步骤乱序 | 吞吐（traces/s） | P50（ms） | P95（ms） |
|---:|---:|---:|---:|---:|---:|
| 1 | 100 | **0** | 65,197.55 | 0.004 | 0.026 |
| 8 | 100 | **0** | 94,091.08 | 0.007 | 0.082 |
| 32 | 100 | **0** | 107,009.10 | 0.011 | 0.347 |

---

## 五、开源与社区发帖摘要模板（可直接复用）

### 中文社区版（V2EX / 即刻 / 知乎）
> 开源了一个面向工具调用 Agent 的确定性审计与回放引擎 **AgentLens**（Go 控制面 + Rust `tokio` 并发回放/规则内核 + PostgreSQL）。核心解决三个痛点：① 自动追踪工具参数来自用户输入还是上游数据库返回；② 断网 100% 确定性回放；③ 在 `write_op` 写库前拦截越权调用并精准定位第一处偏离（`refunds` 脏写归零 + CI 门禁非 0 退出）。支持 HTTP Tool Proxy、标准 MCP Server 和 OpenAI/Ollama 兼容 API，`git clone` 后一条命令即可复现 100 条盲测评测与并发 1/8/32 压测数据，欢迎提 Issue 和 PR！

### English Post Template (Reddit r/LocalLLaMA / Hacker News)
> **AgentLens (Go + Rust + Postgres): Deterministic Offline Replay, Provenance Tagging & Pre-Write Gate for Tool-Calling Agents**
>
> Instead of relying on non-deterministic LLM-as-a-Judge post-mortems, AgentLens tracks parameter provenance (`user_input` vs `tool_result` vs `policy` vs `llm_plan`), replays recorded traces 100% offline from isolated state snapshots, and runs a deterministic Rust rules engine (`tokio` + `JoinSet` + `Semaphore` + bounded `mpsc` + `sqlx`) to pinpoint the exact **first deviation step** and block unauthorized `write_op` calls before they hit the database. Works with any external Agent via HTTP Tool Proxy, stdio MCP Server (`record`/`replay`/`audit`), or OpenAI/Ollama-compatible endpoints. One command reproduces the 100-trace blind fault-injection eval, Who&When schema benchmark converter, pre-write CI gate (`writes == 0`), and concurrency 1/8/32 stress benchmark (`out_of_order == 0`, ~107k traces/s).
