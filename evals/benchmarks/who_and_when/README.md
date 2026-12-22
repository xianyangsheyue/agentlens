# Who&When 公开基准子集对接说明

## 1. 数据集来源与 Schema

**Who&When** 来自 ICML 2025 论文 *Which Agent Causes Task Failures and When? On Automated Failure Attribution of LLM Multi-Agent Systems*（Zhang et al.）：

- Hugging Face 官方仓库：`https://huggingface.co/datasets/Kevin355/Who_and_When`
- GitHub 论文仓库：`https://github.com/mingyin1/Agents_Failure_Attribution`

每条原始样本包含：
- `question_ID` / `question` / `ground_truth`
- `history`：0-based 多 Agent 交互步骤数组（`role`, `name`, `content`）
- `mistake_agent`：导致失败的责任 Agent（如 `WebSurfer`、`FileSurfer`、`Coder`、`Orchestrator`）
- `mistake_step`：0-based 关键错误步号（字符串或整数，转换到 AgentLens 后对应 `step_seq = mistake_step + 1`）
- `mistake_reason`：自然语言归因说明

## 2. 转换与盲测隔离原则

- 转换器（Go 内置 `agentlens convert-benchmark` 及独立脚本 [convert_who_and_when.py](file:///c:/Gemini/agentlens/evals/scripts/convert_who_and_when.py)）严格将 `mistake_step` / `mistake_agent` / `mistake_reason` 剥离到独立的隐藏标签文件 `labels.json`，送入 Rust 规则引擎的 `traces.json` **完全不含标签**。
- `sample_raw/who_and_when_subset.json` 是离线可复现的 **Schema 对齐子集（16 条：12 条故障 + 4 条成功）**，刻意同时包含：
  1. **确定性工具异常类失败**（如 `FileNotFoundError`、`HTTP 404`、`Traceback`、`SyntaxError`、`Permission denied` 等，Rust `POL-005` 可确定性命中并精准定位步号）；
  2. **纯语义推理错误**（如 Agent 总结错误年份/误读条件，无确定性工具异常信号——用以如实评估确定性规则引擎的能力边界，不造假 100%）。

## 3. 替换为官方完整 Who&When 数据集

只需运行拉取脚本把官方 `Kevin355/Who_and_When` JSON 放到 `official_raw/`，再把目录传给 `agentlens eval` 即可零代码改动切换：

```powershell
# 1. 拉取官方数据（需联网）
.\evals\benchmarks\who_and_when\fetch_official.ps1

# 2. 用官方子集运行盲测评测
.\bin\agentlens.exe eval --who-and-when-dir evals\benchmarks\who_and_when\official_raw
```
