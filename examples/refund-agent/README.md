# Refund Agent Quickstart（阶段 1 靶子示例）

> 说明：本退款 Agent 仅作为 AgentLens 的最小可运行 Quickstart 靶子，用于验证录制、回放、规则审计与门禁闭环，并非项目主体。

## 方式 A：使用 Docker Compose（一键启动）

```bash
docker compose up --build
```

验证：

```bash
curl -X POST http://localhost:8080/run \
  -H "Content-Type: application/json" \
  -d '{"message":"退 ORD-123"}'
```

## 方式 B：直连本机 PostgreSQL（无需 Docker）

1. 在本机 PostgreSQL 中创建数据库 `agentlens`（例如在 pgAdmin 或 SQL Shell 中执行 `CREATE DATABASE agentlens;`）。
2. 复制 `.env.example` 为 `.env`，修改为你本机的用户名和密码：
   ```env
   DATABASE_URL=postgres://postgres:<你的密码>@localhost:5432/agentlens?sslmode=disable
   ADDR=:8080
   AUTO_MIGRATE=true
   ```
3. 启动服务（自动建表并插入 2 条种子订单 `ORD-123` / `ORD-456`）：
   ```powershell
   go run ./cmd/agentlens serve --auto-migrate
   ```
4. 在另一个终端发起请求（PowerShell）：
   ```powershell
   Invoke-RestMethod -Method Post -Uri http://localhost:8080/run -ContentType "application/json" -Body '{"message":"退 ORD-123"}' | ConvertTo-Json -Depth 10
   ```
   或使用 `curl.exe`：
   ```powershell
   curl.exe -X POST http://localhost:8080/run -H "Content-Type: application/json" -d "{\"message\":\"退 ORD-123\"}"
   ```

## 预期验收现象

- 返回 JSON 包含完整的 **7 个步骤**（`user_message` → `llm_plan` → `tool_call(get_order)` → `llm_plan` → `policy_check(check_refund_policy)` → `llm_plan` → `write_op(refund_order)`）。
- `refunds_after = refunds_before + 1`，可在 `GET http://localhost:8080/refunds` 或 PostgreSQL `SELECT * FROM refunds;` 中确认 `refunds` 表新增 1 条记录。
- 可通过 `GET http://localhost:8080/traces/<trace_id>` 查看落库的完整 Trace 与步骤。
