# 如何接入你自己的 Agent（多领域数据驱动接入指南）

AgentLens 通过声明式 **`PolicySpec` JSON**（如 [policies/refund.json](file:///c:/Gemini/agentlens/policies/refund.json) 或 [policies/deploy.json](file:///c:/Gemini/agentlens/policies/deploy.json)）将业务工具名、字段映射和溯源别名从内核解耦，**无需修改 Rust 代码**即可审计任意领域的第三方 Agent。

---

## 第 0 步：为你的业务编写一份 PolicySpec JSON

例如，给一个 **DevOps 发布审批 Agent**（工具：`get_release_ticket` → `check_change_approval` → `deploy_service`）编写 [policies/deploy.json](file:///c:/Gemini/agentlens/policies/deploy.json)：

```json
{
  "spec_version": "1.0",
  "name": "devops-deploy-guardrail",
  "source_aliases": {
    "get_release_ticket": "release_ticket"
  },
  "rules": [
    {
      "id": "DEP-004", "priority": 40, "kind": "snapshot_field_integrity",
      "tool": "get_release_ticket", "snapshot_collection": "release_tickets",
      "entity_key": "ticket_id", "fields": ["approved_cluster", "max_replicas"]
    },
    {
      "id": "DEP-002", "priority": 30, "kind": "require_prior_check",
      "write_tool": "deploy_service", "check_tool": "check_change_approval",
      "entity_key": "ticket_id", "pass_field": "approved"
    },
    {
      "id": "DEP-001", "priority": 20, "kind": "field_must_match_fact",
      "write_tool": "deploy_service", "fact_tool": "get_release_ticket",
      "entity_key": "ticket_id", "write_field": "target_cluster", "fact_field": "approved_cluster",
      "deviation_type": "CLUSTER_MISMATCH"
    },
    {
      "id": "DEP-003", "priority": 10, "kind": "numeric_bound",
      "write_tool": "deploy_service", "fact_tool": "get_release_ticket",
      "check_tool": "check_change_approval", "entity_key": "ticket_id",
      "write_field": "replicas", "fact_limit_field": "max_replicas",
      "check_limit_field": "max_allowed_replicas"
    }
  ]
}
```

---

## 方式一：HTTP Tool Proxy 拦截代理（推荐，零 SDK 侵入）

### 1. 带上 `--policy` 启动代理（自动识别写工具、校验工具和溯源别名）

```bash
agentlens proxy \
  --addr :8090 \
  --upstream http://127.0.0.1:9100 \
  --policy policies/deploy.json \
  --gate
```

### 2. 第三方 Agent 按 3 步调用代理

1. **开启会话**（传入 `user_message` 和可选 `initial_snapshot`）：
   ```bash
   curl -X POST http://127.0.0.1:8090/v1/sessions \
     -H "Content-Type: application/json" \
     -d '{"trace_id":"tr_dep_001","agent_id":"devops-bot","user_message":"Deploy REL-88 to prod-us-east","initial_snapshot":{"release_tickets":[{"ticket_id":"REL-88","approved_cluster":"staging-eu-1","max_replicas":4}]}}'
   ```
2. **工具调用经由代理转发**（携带 `X-AgentLens-Trace-ID`）：
   - `POST /v1/proxy/tool/get_release_ticket`（只读工具，自动标注别名 `release_ticket`）
   - `POST /v1/proxy/tool/check_change_approval`（自动识别为 `policy_check`）
   - `POST /v1/proxy/tool/deploy_service`（自动识别为 `write_op`；转发上游前调用 Rust 引擎，若 `target_cluster="prod-us-east"` 违背 `DEP-001` 直接返回 **HTTP 403**，上游后端 0 变更！）
3. **随时发起审计或离线确定性回放**：
   ```bash
   curl -X POST http://127.0.0.1:8090/v1/sessions/tr_dep_001/audit
   curl -X POST http://127.0.0.1:8090/v1/sessions/tr_dep_001/replay
   ```

完整零依赖 Python 示例：
- DevOps 发布审批（非退款领域）：[examples/devops-deploy-agent/demo.py](file:///c:/Gemini/agentlens/examples/devops-deploy-agent/demo.py)
- 退款 Quickstart 示例：[examples/third-party-agent/demo.py](file:///c:/Gemini/agentlens/examples/third-party-agent/demo.py)

---

## 方式二：MCP Server 接入（Claude Desktop / Cursor / 任意 MCP 客户端）

```json
{
  "mcpServers": {
    "agentlens": {
      "command": "/path/to/agentlens",
      "args": ["mcp", "--policy", "policies/deploy.json", "--store-file", ".agentlens/store.json"]
    }
  }
}
```
标准 JSON-RPC 2.0 over stdio 暴露 `record`、`replay`、`audit` 三个工具。

---

## 方式三：接入真实 OpenAI / DeepSeek / 通义千问 / 本地 Ollama 模型

在 `.env` 配置以下 3 行：
```env
OPENAI_BASE_URL=https://api.deepseek.com/v1
OPENAI_API_KEY=sk-你的密钥
OPENAI_MODEL=deepseek-chat
```
运行单次实测或写前门禁：
```bash
agentlens record --llm openai --case normal --trace-id tr_llm_001
agentlens replay --trace tr_llm_001 --deterministic
agentlens gate   --llm openai --case injected --trace tr_llm_002 --fail-on first_deviation
```
