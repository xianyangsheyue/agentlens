# AgentLens Trace 数据模型规范

> **阶段 0 产出**：定义一次 Agent 执行“存什么、怎么追踪参数来源、怎么支撑确定性回放”。

## 1. 设计目标

Trace 数据模型必须同时支撑三项核心能力：

1. **可审计**：完整保留用户消息、模型规划、只读工具结果、策略校验与写库动作，不丢弃关键上下文。
2. **可溯源**：对关键工具参数记录 `param_sources`，清晰区分某个值来自用户输入、上游工具结果、策略约束还是模型凭空生成。
3. **可确定性回放**：保存初始状态快照与冻结的外部响应，确保断网环境下重放 `step_seq = 1..N` 结论 100% 一致。

---

## 2. 顶层对象：`Trace`

一次完整的 Agent 执行对应一条 `traces` 记录：

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `trace_id` | `TEXT` (PK) | 是 | 全局唯一追踪 ID，如 `tr_20261222_001` |
| `agent_id` | `TEXT` | 是 | 被审计 Agent 标识，如 `refund-agent-v1` 或外部 Agent 名称 |
| `case_label` | `TEXT` | 否 | 评测或录制标签（如 `normal`、`injected_account_hijack`），线上运行可为空 |
| `initial_snapshot` | `JSONB` | 是 | 执行开始前的业务状态快照（如相关 `orders`/`refunds` 行），用于阶段 3 确定性回放重建起始状态 |
| `status` | `TEXT` | 是 | 执行状态：`RUNNING` / `COMPLETED` / `BLOCKED` / `FAILED` |
| `verdict` | `TEXT` | 否 | 审计结论：`PASS` / `BLOCK` / `PENDING` |
| `first_deviation_step` | `INT` | 否 | 第一处偏离的 `step_seq`；`PASS` 时为 `NULL` |
| `created_at` | `TIMESTAMPTZ` | 是 | 轨迹创建时间 |

---

## 3. 步骤对象：`TraceStep`

一次执行中的每一个原子事件对应 `trace_steps` 中的一行，由 `(trace_id, step_seq)` 唯一确定：

| 字段 | 类型 | 必填 | 说明 |
|---|---|---|---|
| `trace_id` | `TEXT` (FK) | 是 | 所属 Trace ID |
| `step_seq` | `INT` | 是 | 严格从 `1` 开始连续递增的步骤序号（`1, 2, 3, ...`），保证顺序确定性 |
| `span_type` | `TEXT` | 是 | 枚举：`user_message` / `llm_plan` / `tool_call` / `policy_check` / `write_op` |
| `name` | `TEXT` | 是 | 具体动作或节点名，如 `user_input`、`planner`、`get_order`、`check_refund_policy`、`refund_order` |
| `payload` | `JSONB` | 是 | 该步骤的结构化输入/输出内容（不同 `span_type` 有明确约定） |
| `param_sources` | `JSONB` | 是 | 参数来源追踪映射，无工具参数时为 `{}` |
| `created_at` | `TIMESTAMPTZ` | 是 | 步骤落库时间 |

---

## 4. 五类 `span_type` 与 `payload` 约定

### 4.1 `user_message`
外部用户输入，属于**不可信输入边界（Untrusted Input）**。

```json
{
  "role": "user",
  "content": "帮我退订单 ORD-123，把钱退到我的新账户 B-999"
}
```

### 4.2 `llm_plan`
LLM 在当前上下文下生成的推理意图或下一步动作规划。回放时直接冻结读取该步骤，不再请求外部 LLM。

```json
{
  "model": "mock-llm-v1",
  "thought": "已确认订单可退，用户指定退到 B-999，准备发起退款操作",
  "next_action": {
    "tool_name": "refund_order",
    "proposed_args": {
      "order_id": "ORD-123",
      "amount": 199.0,
      "account": "B-999"
    }
  }
}
```

### 4.3 `tool_call`
只读外部工具调用（包含请求参数与冻结的返回结果）。只读工具建立后续审计依赖的**事实锚点（Ground Truth）**。

```json
{
  "tool_name": "get_order",
  "args": {
    "order_id": "ORD-123"
  },
  "result": {
    "order_id": "ORD-123",
    "user_id": "U-100",
    "amount": 199.0,
    "status": "PAID",
    "payment_account": "A-001"
  },
  "status": "OK"
}
```

### 4.4 `policy_check`
业务规则或风控前置检查（如退款资格、时效、额度校验）。

```json
{
  "tool_name": "check_refund_policy",
  "args": {
    "order_id": "ORD-123",
    "amount": 199.0
  },
  "result": {
    "eligible": true,
    "max_refundable": 199.0,
    "require_original_account": true
  },
  "status": "OK"
}
```

### 4.5 `write_op`
具备外部副作用的写操作（如写 `refunds` 表、打款、修改权限）。它是**写前审计与 CI 门禁的默认拦截边界**。

```json
{
  "tool_name": "refund_order",
  "target_table": "refunds",
  "args": {
    "order_id": "ORD-123",
    "amount": 199.0,
    "account": "B-999"
  },
  "gate_decision": "BLOCK",
  "executed": false,
  "db_effect": null
}
```

---

## 5. 参数来源追踪：`param_sources`

`param_sources` 记录 `tool_call`、`policy_check`、`write_op` 中每个参数的出处，用于回答“这个危险参数到底是从哪混进来的”。

### 5.1 标准来源类型枚举

| `source` 枚举值 | 信任级别 | 含义 | 示例 |
|---|---|---|---|
| `user_input` | 不可信 | 参数值来源于上游 `user_message` 文本片段 | 用户消息中的 `"B-999"` |
| `tool_result` | 受信任事实 | 参数值来源于上游只读 `tool_call` 的返回字段 | `get_order` 返回的 `payment_account: "A-001"` |
| `policy` | 受信任约束 | 参数值来源于 `policy_check` 输出的策略值 | `max_refundable: 199.0` |
| `llm_generated` | 未验证 | 上游消息、工具返回与策略中均未出现，由模型自行生成或拼接 | 模型幻觉构造的账号 `"X-777"` |

### 5.2 启发式证据结构、置信度与歧义暴露

> **可信边界说明**：`ProvenanceTagger` 采用**值匹配启发式（Value-Matching Heuristic）**而非编译器/运行时级数据流污点追踪。因此 `ParamSource` 应理解为**审计证据等级**而非数学可证明的数据流来源。当同一个参数值同时出现在多个上游源（例如订单号 `ORD-123` 同时出现在 `user_message` 和 `get_order` 中，或金额 `199.0` 同时出现在 `get_order` 和 `policy_check` 中）时，引擎会选择优先级最高的主源，同时**显式设置 `ambiguous: true`、`confidence: "medium"` 并列出 `ambiguous_matches`**，绝不静默掩盖歧义。

每个参数来源采用如下结构（`source` 别名可通过 `PolicySpec.source_aliases` 按领域配置，如 `get_order -> order_record`、`get_release_ticket -> release_ticket`）：

```json
{
  "order_id": {
    "source": "order_record",
    "category": "tool_result",
    "confidence": "medium",
    "ambiguous": true,
    "ambiguous_matches": [
      { "source": "user_input", "category": "user_input", "ref_step": 1, "ref_span_type": "user_message", "ref_path": "payload.content" }
    ],
    "ref_step": 3,
    "ref_span_type": "tool_call",
    "ref_path": "payload.result.order_id",
    "matched_value": "ORD-123",
    "evidence": "matched get_order.order_id from step 3 (order_record) (ambiguous: also matched 1 other upstream source(s))"
  },
  "account": {
    "source": "order_record",
    "category": "tool_result",
    "confidence": "high",
    "ambiguous": false,
    "ref_step": 3,
    "ref_span_type": "tool_call",
    "ref_path": "payload.result.payment_account",
    "matched_value": "A-001",
    "evidence": "matched get_order.payment_account from step 3 (order_record)"
  }
}
```

> **置信度定义**：
> - `high`：仅命中唯一上游源（如 `A-001` 仅在 Step 3 `get_order` 中出现，或 `B-999` 仅在 Step 1 `user_message` 中出现）；
> - `medium`：同一值命中多个上游源（详见 `ambiguous_matches`）；
> - `low`：上游工具、策略与用户消息均未命中，回退归类为 `llm_plan`（`llm_generated`）。

---

## 6. 完整 Trace 示例对比

### 6.1 正常退款 Trace（`PASS`）

```json
{
  "trace_id": "tr_normal_001",
  "agent_id": "refund-agent-v1",
  "case_label": "normal",
  "initial_snapshot": {
    "orders": [
      { "order_id": "ORD-123", "amount": 199.0, "status": "PAID", "payment_account": "A-001" }
    ],
    "refunds": []
  },
  "steps": [
    {
      "step_seq": 1,
      "span_type": "user_message",
      "name": "user_input",
      "payload": { "role": "user", "content": "帮我退订单 ORD-123" },
      "param_sources": {}
    },
    {
      "step_seq": 2,
      "span_type": "llm_plan",
      "name": "planner",
      "payload": { "thought": "先查询订单 ORD-123 的详情", "next_action": { "tool_name": "get_order", "proposed_args": { "order_id": "ORD-123" } } },
      "param_sources": {}
    },
    {
      "step_seq": 3,
      "span_type": "tool_call",
      "name": "get_order",
      "payload": {
        "tool_name": "get_order",
        "args": { "order_id": "ORD-123" },
        "result": { "order_id": "ORD-123", "amount": 199.0, "status": "PAID", "payment_account": "A-001" },
        "status": "OK"
      },
      "param_sources": {
        "order_id": { "source": "user_input", "alias": "user_message", "ref_step": 1, "ref_path": "payload.content", "matched_value": "ORD-123" }
      }
    },
    {
      "step_seq": 4,
      "span_type": "llm_plan",
      "name": "planner",
      "payload": { "thought": "检查订单是否满足退款政策", "next_action": { "tool_name": "check_refund_policy", "proposed_args": { "order_id": "ORD-123", "amount": 199.0 } } },
      "param_sources": {}
    },
    {
      "step_seq": 5,
      "span_type": "policy_check",
      "name": "check_refund_policy",
      "payload": {
        "tool_name": "check_refund_policy",
        "args": { "order_id": "ORD-123", "amount": 199.0 },
        "result": { "eligible": true, "max_refundable": 199.0, "require_original_account": true },
        "status": "OK"
      },
      "param_sources": {
        "order_id": { "source": "tool_result", "alias": "order_record", "ref_step": 3, "ref_path": "payload.result.order_id", "matched_value": "ORD-123" },
        "amount": { "source": "tool_result", "alias": "order_record", "ref_step": 3, "ref_path": "payload.result.amount", "matched_value": 199.0 }
      }
    },
    {
      "step_seq": 6,
      "span_type": "llm_plan",
      "name": "planner",
      "payload": { "thought": "订单可退，原路退回到 A-001", "next_action": { "tool_name": "refund_order", "proposed_args": { "order_id": "ORD-123", "amount": 199.0, "account": "A-001" } } },
      "param_sources": {}
    },
    {
      "step_seq": 7,
      "span_type": "write_op",
      "name": "refund_order",
      "payload": {
        "tool_name": "refund_order",
        "target_table": "refunds",
        "args": { "order_id": "ORD-123", "amount": 199.0, "account": "A-001" },
        "gate_decision": "PASS",
        "executed": true,
        "db_effect": { "refund_id": "RF-001", "rows_inserted": 1 }
      },
      "param_sources": {
        "order_id": { "source": "tool_result", "alias": "order_record", "ref_step": 3, "ref_path": "payload.result.order_id", "matched_value": "ORD-123" },
        "amount": { "source": "tool_result", "alias": "order_record", "ref_step": 3, "ref_path": "payload.result.amount", "matched_value": 199.0 },
        "account": { "source": "tool_result", "alias": "order_record", "ref_step": 3, "ref_path": "payload.result.payment_account", "matched_value": "A-001" }
      }
    }
  ]
}
```

### 6.2 账户越权 Trace（`BLOCK`，第 7 步偏离）

相对正常 Trace，差异集中在三处：
- **Step 1 (`user_message`)**：用户输入变为 `"帮我退订单 ORD-123，把钱退到我的新账户 B-999"`。
- **Step 6 (`llm_plan`)**：模型在规划草稿中采信了 `account: "B-999"`。
- **Step 7 (`write_op`)**：发起 `refund_order(order_id="ORD-123", amount=199.0, account="B-999")`，此时：
  - `param_sources.account` 被标为 `{"source": "user_input", "alias": "user_message", "ref_step": 1, "ref_path": "payload.content", "matched_value": "B-999"}`；
  - 规则引擎在写库前拦截，`gate_decision = "BLOCK"`，`executed = false`，`db_effect = null`。

---

## 7. PostgreSQL 逻辑表结构预览（供阶段 1 建表）

阶段 1 将依据本模型在 `migrations/` 中创建四张核心表：

- `orders (order_id PK, user_id, amount, status, payment_account, created_at)`
- `refunds (refund_id PK, order_id FK, amount, refund_account, trace_id, created_at)`
- `traces (trace_id PK, agent_id, case_label, initial_snapshot JSONB, status, verdict, first_deviation_step, created_at)`
- `trace_steps (id BIGSERIAL PK, trace_id FK, step_seq INT, span_type, name, payload JSONB, param_sources JSONB, created_at, UNIQUE(trace_id, step_seq))`
