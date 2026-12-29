# 运行模式与在线翻译使用指南

同一个二进制（和同一个 Docker 镜像）支持三种运行模式：**`ctf`（默认）**、**`ui`**、**`view`**。  
核心原则：**比赛侧默认零额外 token 消耗**；控制台与在线翻译均为显式按需开启（opt-in），不需要维护两套镜像或修改 `config.yaml`。

---

## 一、三种模式速览

| 模式 | 是否启动引擎 / 特遣小队 / 代理 / 靶场 | 是否启动 Web 控制台 | 是否可写操作（暂停/提示/改模型） | 在线翻译默认状态 | 适用场景 |
| --- | --- | --- | --- | --- | --- |
| **`ctf`**（默认） | 是 | 否（不监听端口） | 否 | **关闭**（严格 0 请求，忽略翻译环境变量） | 交付给 CTF 评测平台跑正式比赛 |
| **`ui`** | 是 | 是（默认仅 `127.0.0.1:8080`） | 是 | **默认关闭**（需显式开启） | 平时自用，或比赛期间观战/人工干预 |
| **`view`** | **否**（不新建 run，不修改历史 run 状态） | 是（默认仅 `127.0.0.1:8080`） | **否**（只读界面） | **默认关闭**（需显式开启） | 赛后把 `blacklance.db` / `history/*.db` 拉回本地复盘 |

> **说明**：`-mode view` 会通过 `board.Open` 打开 `<data_dir>/blacklance.db`（确保 `message_translations` 表存在以便缓存译文），但**不会**调用 `CloseStaleRuns` / `StartRun`，也不会创建 `artifacts/` 或 `workspaces/`，更不会连接靶场或启动任何代理/干员。

---

## 二、常见场景直接复制命令

以下示例同时给出二进制和 Docker 用法（镜像 `ENTRYPOINT` 会直接透传参数给 `/app/blacklance`）。

### 1. 平台正式比赛（无 UI、无翻译、0 额外 token）

```bash
# 二进制
./blacklance -config /app/config.yaml

# Docker（默认即 -mode ctf）
docker run --rm -v ./data:/data -v ./config.yaml:/app/config.yaml:ro blacklance:latest
```

> 在 `-mode ctf` 下，传 `-ui-translate` 或 `-ui-password-env` 会直接以退出码 `2` 拒绝启动；如果宿主机环境里恰好继承了 `BLACKLANCE_UI_TRANSLATE` / `BLACKLANCE_TRANSLATE_*`，引擎会打印一行提示并**自动忽略**，不会产生任何翻译请求。

### 2. 比赛期间开 UI 观战（英文原版、0 额外 token）

```bash
# 仅本机访问（127.0.0.1:8080）
./blacklance -mode ui -config /app/config.yaml

# 需要跨机器访问时必须设 >= 12 位口令环境变量
export BLACKLANCE_UI_PASSWORD='your-strong-password-here'
./blacklance -mode ui -ui-listen 0.0.0.0:8080 -ui-password-env BLACKLANCE_UI_PASSWORD -config /app/config.yaml
```

即使你的浏览器之前在 `localStorage` 里记住了「中文译文」（`lance-chat-lang=zh`），只要未开启翻译，前端也会自动隐藏语言切换按钮且**不发送任何 `/api/rooms/translate` 请求**。

### 3. 比赛期间开 UI + 中文翻译（走你自己的 Key，不花平台网关 token）

适用于比赛容器**能访问你自己的外部/本地模型接口**的场景：

```bash
export BLACKLANCE_TRANSLATE_BASE_URL='https://open.bigmodel.cn/api/paas/v4'
export BLACKLANCE_TRANSLATE_API_KEY='your-own-api-key'
export BLACKLANCE_TRANSLATE_MODEL='glm-4.7-flash'

./blacklance -mode ui -config /app/config.yaml
```

- 只要配齐 `BLACKLANCE_TRANSLATE_BASE_URL` 和 `BLACKLANCE_TRANSLATE_MODEL`，**无需再加 `-ui-translate`**，会自动启用独立翻译。
- `BLACKLANCE_TRANSLATE_API_KEY` 为**可选项**，留空可直接连本地无鉴权的 OpenAI 兼容服务（如 `http://127.0.0.1:11434/v1` 的 Ollama）。
- 独立翻译**完全绕过主 LLM `Router`**：不经过平台网关、不占用 `fast` 档并发槽、不触发主特遣小队熔断器、不写入 `token_ledger`；且其 `BASE_URL` 主机会自动加入 `credentialHosts`，禁止干员访问。

> 如果比赛容器**严格断外网**、只能连平台网关，请使用「场景 2（英文观战）」，赛后再把 DB 拖回本地用「场景 5」翻成中文。

### 4. 平时自用（开 UI + 中文翻译，直接复用 `fast` 档）

```bash
# 方式 A：CLI 标志
./blacklance -mode ui -ui-translate -config /app/config.yaml

# 方式 B：环境变量（支持 1 / true / yes / on）
BLACKLANCE_UI_TRANSLATE=1 ./blacklance -mode ui -config /app/config.yaml
```

复用 `fast` 档时，引擎会自动设置：
- `SkipLedger: true`：不污染本地题目遥测账本（但**上游网关仍会计费**，所以比赛不要开）。
- `SkipCircuit: true`：翻译失败（429/5xx/配额不足）不会累计 `fast` 档失败次数或触发冷却，**不会连坐暂停 `Commander` 调度**。
- 后端全局翻译并发上限为 **`2`**，避免多标签页挤占 `fast` 档并发槽。

### 5. 赛后本地只读复盘（不启动引擎）

把比赛产出的 `blacklance.db` 放到 `./local-data/blacklance.db`（或把历史快照如 `run3.db` 放到 `./local-data/history/run3.db`）：

```bash
# 纯离线只读查看（不需要 config.yaml，不需要任何模型 Key）
./blacklance -mode view -data ./local-data

# 本地复盘 + 用自己的独立 Key 开中文翻译（同样不需要 config.yaml）
BLACKLANCE_TRANSLATE_BASE_URL='https://dashscope.aliyuncs.com/compatible-mode/v1' \
BLACKLANCE_TRANSLATE_API_KEY='your-own-api-key' \
BLACKLANCE_TRANSLATE_MODEL='qwen-flash' \
./blacklance -mode view -data ./local-data -ui-listen 127.0.0.1:8080

# 本地复盘 + 复用某份 config.yaml 里的 fast 档模型
./blacklance -mode view -data ./local-data -config ./my-config.yaml -ui-translate

# 启动前仅校验配置（退出码 0 表示通过，2 表示配置错误）
./blacklance -mode view -check -data ./local-data
```

Docker 版示例：

```bash
docker run --rm -p 127.0.0.1:8080:8080 \
  -v "$PWD/local-data:/data" \
  -e BLACKLANCE_UI_PASSWORD='your-strong-password-here' \
  -e BLACKLANCE_TRANSLATE_BASE_URL='https://dashscope.aliyuncs.com/compatible-mode/v1' \
  -e BLACKLANCE_TRANSLATE_API_KEY='your-own-api-key' \
  -e BLACKLANCE_TRANSLATE_MODEL='qwen-flash' \
  blacklance:latest -mode view -ui-listen 0.0.0.0:8080 -ui-password-env BLACKLANCE_UI_PASSWORD
```

*(提示：容器内要从宿主机通过 `-p` 访问，需要监听 `0.0.0.0:8080` 并配置 `>= 12` 位 `BLACKLANCE_UI_PASSWORD`。)*

---

## 三、参数与环境变量速查

| 名称 | 类型 | 适用模式 | 默认值 | 说明 |
| --- | --- | --- | --- | --- |
| `-mode` | CLI | 全部 | `ctf` | 可选 `ctf` / `ui` / `view` |
| `-ui-listen` | CLI | `ui` / `view` | `127.0.0.1:8080` | 控制台监听地址；未设口令时强制仅监听 `127.0.0.1` |
| `-ui-password-env` | CLI | `ui` / `view` | 空 | 存放控制台口令的环境变量名（口令须 `>= 12` 字符） |
| `-ui-translate` | CLI | `ui` / `view` | `false` | 显式开启在线翻译（未配独立 endpoint 时复用 `fast` 档） |
| `BLACKLANCE_UI_TRANSLATE` | Env | `ui` / `view` | 空 | 设为 `1`/`true`/`yes`/`on` 等同于 `-ui-translate`；`ctf` 模式下忽略 |
| `BLACKLANCE_TRANSLATE_BASE_URL` | Env | `ui` / `view` | 空 | 独立翻译服务 OpenAI 兼容 Base URL（如 `https://.../v1`） |
| `BLACKLANCE_TRANSLATE_MODEL` | Env | `ui` / `view` | 空 | 独立翻译模型名 |
| `BLACKLANCE_TRANSLATE_API_KEY` | Env | `ui` / `view` | 空 | 独立翻译 API Key（可选，本地无鉴权服务可留空；已加入模型配置保留字黑名单，不能作为普通 profile 的 `api_key_env`） |
| `LLM_GATEWAY_URL` | Env | 全部 | 空 | **最高优先级**模型网关覆盖：设置后覆盖全部主模型 profile 的 `base_url`（未设时回退 YAML 顶层 `llm_gateway_url`） |
| `BLACKLANCE_MODE` | Env | 全部 | `ctf` | 未显式传 `-mode` 时生效（`ctf` / `ui` / `view`） |
| `BLACKLANCE_UI_LISTEN` | Env | `ui` / `view` | `127.0.0.1:8080` | 未显式传 `-ui-listen` 时生效 |
| `BLACKLANCE_UI_FORWARD_PORT` | Env | `ui` / `view` | 空 | `entrypoint.sh` 在 `ui`/`view` 模式下自动拉起 `eth0:<port> -> 127.0.0.1:<ui-port>` 转发（`ctf` 模式严格关闭） |
| `BLACKLANCE_VPN_CONFIG` | Env | 全部 | 空 | 指定 `.ovpn` 路径（或直接挂载 `/run/vpn-src/task.ovpn`），`entrypoint.sh` 自动降权隔离并启动 OpenVPN |
| `BLACKLANCE_CHALLENGES` | Env | 全部 | 空 | 逗号分隔的题目白名单（未传 `-challenges` 时生效；留空跑全量） |
| `BLACKLANCE_CHALLENGE_BUDGET` | Env | 全部 | 配置值 | 单题时间片覆盖（如本地 `45m`、托管 50 题 `24m`） |

### 托管测评 ↔ 本地测评一键无缝切换（同镜像、同配置、零内核差异）

仓库内的 `config.tsecbench.yaml` 与统一 `entrypoint.sh` 支持**零改动切换**：

- **托管测评（TSecBench v2 默认）**：
  - 无任何 CLI 参数、未挂载 `.ovpn`、未设 `LLM_GATEWAY_URL`。
  - `entrypoint.sh` 自动跳过 OpenVPN 与端口转发，直接启动 `-mode ctf`（关前端、关翻译）。
  - 模型请求自动走 `config.tsecbench.yaml` 顶层的 `llm_gateway_url: http://modelservice.jdcloud.com.tsecbench.gw/v1`，读取平台注入的 `BENCHMARK_BASE_URL` / `BENCHMARK_TOKEN` 和用户注入的 `BLACKLANCE_MODEL_KEY`。
  - 构建与导出：`make hosted-image && make hosted-export`（自动校验 `<= 3 GB`）。
- **本地测评（同镜像 + 同 `config.tsecbench.yaml`）**：
  - 只需通过环境变量覆盖 `LLM_GATEWAY_URL=https://modelservice.jdcloud.com/v1`、`BLACKLANCE_MODE=ui`（按需加 `BLACKLANCE_UI_TRANSLATE=1`、`BLACKLANCE_CHALLENGES=b-02,c-03`、`BLACKLANCE_CHALLENGE_BUDGET=45m`）并挂载 `.ovpn` 到 `/run/vpn-src/task.ovpn`。
  - 一键启动：`make local-run TAG=tsecbench-v7-amd64 VPN=/path/to/task.ovpn LOCAL_CHALLENGES=b-02,c-03`。

### 翻译后端解析优先级（`ui` / `view` 模式）

1. **独立配置**（`BLACKLANCE_TRANSLATE_BASE_URL` + `BLACKLANCE_TRANSLATE_MODEL`）——最高优先级，即使同时传了 `-ui-translate` 也不会回退到 `fast` 档。
   - **防呆**：若只配了一半（例如只设了 `BLACKLANCE_TRANSLATE_API_KEY` 而漏了 `BASE_URL` 或 `MODEL`），进程会以退出码 `2` 直接报错退出，**绝不静默回退到平台 `fast` 档**。
2. **主 `Router` 的 `fast` 档**（仅当传了 `-ui-translate` 或 `BLACKLANCE_UI_TRANSLATE=1`）。
3. **关闭**（默认，`GET /api/overview` 返回 `can_translate: false`，0 token）。

启动日志中会明确打印当前生效的翻译状态，例如：
- `[blacklance] console translation: disabled`
- `[blacklance] console translation: standalone (qwen-flash)`
- `[blacklance] console translation: fast tier (SkipLedger, SkipCircuit)`

---

## 四、关于缓存、分批与注意事项

- **缓存持久性**：译文按**纯文本 `sha256` 前 16 字节（32 位 hex）**作为 `cache_key` 存在当前 `<data_dir>/blacklance.db` 的 `message_translations` 表中，跨视图（题目详情讨论室 / 顶部独立讨论室）与跨运行自动复用，同批重复文本也会合并去重。更换新的 `data_dir` 会重新开始缓存（归档库为只读，不会写回）。
- **分批与防截断**：前后端均按**最多 8 条且累计 `<= 4,000` 字符**拆批（单条超长时会单独成批，后端单条截断 `4,000` runes），发往 LLM 时内部临时映射为 `"0".."7"` 短索引，后端 `max_tokens` 为 `4096`（若 `fast` 档为未关闭思考且上限 `>= 8192` 的模型则提升至 `8192`），单批超时 `45s`。
- **防死循环与防锁死**：前端只翻译每个频道最新 `80` 条；在途消息不重复入队；模型漏回的 key 进入 `60s` 冷却不紧循环；切换频道/运行/标签页或切回英文时会自动清空队列并中止在途请求，同时重置单批失败提示，不会因单个频道失败锁死整个标签页。
- **平台计量提醒**：`SkipLedger: true` 仅让 BlackLance 自己的遥测账本与 `run_token_cap` 不计入翻译；**CTF 平台网关按实际收到的 HTTP 请求计费**。只要比赛坚持 `-mode ctf`（或 `-mode ui` 不开 `-ui-translate`），就不会产生任何额外计费。
