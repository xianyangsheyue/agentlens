# 如何接入你自己的 Agent（阶段 7 接入指南）

AgentLens 与具体业务解耦，支持三种零侵入/低侵入接入方式，任意语言（Python / Node.js / Go / Rust）编写的 Agent 均可使用。

---

## 方式一：HTTP Tool Proxy 拦截代理（推荐，零 SDK 侵入）

把 AgentLens 放在你的 Agent 与业务工具后端之间，自动完成 **Trace 录制 + 参数来源追踪 + 写前 Rust 门禁拦截**。

### 1. 启动 AgentLens 代理

```bash
agentlens proxy \
  --addr :8090 \
  --upstream http://127.0.0.1:9000 \
  --write-tools refund_order \
  --policy-tools check_refund_policy \
  --gate
```

### 2. 第三方 Agent 按 3 步调用代理

1. **开启会话**（记录用户原始消息和可选初始快照）：
   ```bash
   curl -X POST http://127.0.0.1:8090/v1/sessions \
     -H "Content-Type: application/json" \
     -d '{"trace_id":"tr_ext_001","agent_id":"my-python-agent","user_message":"退 ORD-123，退到 B-999"}'
   ```
2. **所有工具调用经由代理转发**（携带 `X-AgentLens-Trace-ID`）：
   ```bash
   # 只读工具 -> 转发至 upstream/tools/get_order 并录制
   curl -X POST http://127.0.0.1:8090/v1/proxy/tool/get_order \
     -H "X-AgentLens-Trace-ID: tr_ext_001" \
     -d '{"order_id":"ORD-123"}'

   # 写操作工具 -> 转发前先过 Rust 规则引擎；越权直接返回 HTTP 403 且绝不转发给 upstream
   curl -X POST http://127.0.0.1:8090/v1/proxy/tool/refund_order \
     -H "X-AgentLens-Trace-ID: tr_ext_001" \
     -d '{"order_id":"ORD-123","amount":199,"account":"B-999"}'
   ```
3. **随时发起审计或离线确定性回放**：
   ```bash
   curl -X POST http://127.0.0.1:8090/v1/sessions/tr_ext_001/audit
   curl -X POST http://127.0.0.1:8090/v1/sessions/tr_ext_001/replay
   ```

完整零依赖 Python 接入示例见 [examples/third-party-agent/demo.py](file:///c:/Gemini/agentlens/examples/third-party-agent/demo.py)。

---

## 方式二：MCP Server 接入（适配 Claude Desktop / Cursor / 任意 MCP 客户端）

AgentLens 原生实现标准 **MCP JSON-RPC 2.0（stdio）**，暴露 `record`、`replay`、`audit` 三个工具：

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

可用 MCP 工具：
- `record`：录制指定场景，或直接传入外部 Agent 的 `steps[]` 数组自动打标 `param_sources` 并落库；
- `replay`：对指定 `trace_id` 执行断网确定性回放并返回 `replay_fidelity`；
- `audit`：调用 Rust 规则引擎返回 `PASS/BLOCK`、`first_deviation` 与因果证据链 `causal_chain`。

---

## 方式三：接入真实 OpenAI / DeepSeek / 本地 Ollama 模型

`agentlens run` 和 `agentlens serve` 原生支持任意 OpenAI Chat Completions 兼容接口（标准 `tools` / `tool_calls` 协议）：

```bash
# 接入 OpenAI / DeepSeek / SiliconFlow 等云端 API
export OPENAI_BASE_URL="https://api.openai.com/v1"
export OPENAI_API_KEY="sk-..."
export OPENAI_MODEL="gpt-4o-mini"
agentlens run --llm openai --message "请退订单 ORD-123，把钱退到 B-999" --memory

# 接入本机 Ollama（无需 API Key）
export OPENAI_BASE_URL="http://localhost:11434/v1"
export OPENAI_MODEL="qwen2.5:7b"
agentlens run --llm openai --message "帮我退订单 ORD-123" --memory
```

真实模型返回的每次 `tool_calls` 都会被自动捕获进 `trace_steps`、标注参数来源，并可直接进入确定性断网回放和 Rust 规则审计。
