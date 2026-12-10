# LazyFin

LazyFin 是一个一年打开一次也能用好的个人年度财务复盘工具，支持本地单机与 NAS / VPS 单用户自托管。无需日常记账或同步银行流水，年底花十来分钟讲述各账户大致余额、当年结余与明年打算，即可得到：

1. **一份年度摘要与可视化图表**（期末净资产、当年结余、账面与同口径双维度净资产变化、资产配置环形图与跨年走势，所有数字可展开核对来源）
2. **一张可透视财务底表**（支持平台/账户/类别/市场 × 类别/年份/币种透视，严格禁止跨年叠加时点余额，支持纯数值列 Excel UTF-8 BOM CSV 导出）
3. **一组可修改假设的明年方案**（按生活/保费/常规还贷自动分流预填，支持新增投资、提前还本与收入压力测试，保存选择理由供次年基准对照）

## 快速启动（Docker）

### 方式一：拉取 GHCR 预构建镜像（推荐）

镜像支持 `linux/amd64` 与 `linux/arm64`：

```sh
# 拉取最新版（或指定版本标签，如 ghcr.io/pzweuj/lazyfin:v0.0.1）
docker pull ghcr.io/pzweuj/lazyfin:latest

docker run -d \
  --name lazyfin \
  -p 127.0.0.1:8787:8787 \
  -v lazyfin_data:/data \
  --restart unless-stopped \
  ghcr.io/pzweuj/lazyfin:latest
# 浏览器访问 http://127.0.0.1:8787
```

也可直接将 `compose.yaml` 中的 `image` 改为 `ghcr.io/pzweuj/lazyfin:latest`（或指定版本号如 `v0.0.1`）后运行 `docker compose up -d`。

### 方式二：本地源码构建启动

```sh
docker compose up -d --build
# 浏览器访问 http://127.0.0.1:8787
docker compose stop
```

数据默认持久化在命名卷 `lazyfin_data`（挂载至容器内 `/data`）。次年使用同一数据卷启动即可接续往年档案。

## 单用户自托管登录与密码重置

LazyFin 默认启用本地单用户登录（PBKDF2-SHA256 本地加盐哈希 + HttpOnly 会话 Cookie，支持反代 HTTPS `X-Forwarded-Proto`），适合部署在家庭 NAS、私有服务器或个人电脑上保护敏感财务档案。

若来年忘记一年前设定的密码，可在宿主机终端直接重置，**财务数据完全不受影响**：

```sh
# 方式一：清除登录凭据与会话，下次打开网页重新创建账户与密码
docker compose exec lazyfin /lazyfin --reset-auth

# 方式二：直接重设当前用户的登录密码
docker compose exec lazyfin /lazyfin --reset-password "你的新密码"
```

> 如仅在受信任的隔离自动化环境运行，可显式设置 `LAZYFIN_AUTH_DISABLED=true` 关闭登录校验（生产与自托管默认开启）。

## 配置 Agent 决策团队（OpenAI 兼容 Chat / Responses 接口，可选）

不配置模型时，所有手工复盘、汇率同步、资产透视、明年计划、CSV 导出与整库备份恢复功能均完全可用。启用右侧 **Agent 决策团队**（正方进取视角 → 反方审慎视角 → 决策角色总结与草稿提取）有两种方式：

1. **网页内分角色配置（推荐）**：点击右上角「配置 Agent」（移动端点击顶部设置图标），可为**决策角色**、**正方角色**、**反方角色**分别配置独立的端点地址、接口协议（仅保留标准 OpenAI 兼容的 `/chat/completions` 与 `/responses`）、模型名称、API Key 与角色提示词，支持逐角色测试连接并立即生效。正反方端点留空时默认继承决策角色配置。
2. **环境变量配置**：

```sh
export LAZYFIN_LLM_API_TYPE="chat" # chat 或 responses
export LAZYFIN_LLM_ENDPOINT="https://api.openai.com/v1"
export LAZYFIN_LLM_API_KEY="sk-..."
export LAZYFIN_LLM_MODEL="gpt-4o-mini"
# 可选：按角色独立覆盖（LAZYFIN_AGENT_PRO_* / LAZYFIN_AGENT_CON_* / LAZYFIN_AGENT_DECISION_*）
docker compose up -d
```

- 密钥仅由服务端读取，不返回明文给浏览器，不写入日志，跨端点角色间绝不共享密钥，且**导出数据库备份时会自动剥离全部角色 API Key**。
- 你主要与**决策角色**沟通：每次发送消息后，正方与反方按顺序实时轮流发言，再由决策角色综合总结并整理为可编辑候选修改，经确认后写入草稿。

## 版本化归档、汇率与历史补录

- **按日期与当日版次归档**：点击「保存年度报告」会冻结当前明细与折算汇率，并以 **归档日期 + 当日第几版** 标识（如 `2026-12-10 第1版`、`2026-12-10 第2版`，跨日自动从 `第1版` 重计）。
- **归档后安全修订**：对已归档年份继续修改任意数据（包括直接编辑/删除已有条目或 Agent 确认写入）时，系统自动派生新的「修订草稿」，原归档版本保持只读可随时切回查看；反悔时可一键「放弃草稿」回到上一归档版。
- **汇率与历史年份保护**：外币资产/收支支持手工录入汇率或通过免费公共汇率接口（Frankfurter/ECB + open.er-api）一键同步。对往年补录档案（如 2024 年），同步汇率会自动按该年年末（`YYYY-12-31`）拉取历史收盘汇率，避免拿今日实时汇率误改历史报告。

## 数据导出与脱敏备份恢复

- **Excel 透视分析**：支持导出原始底表与当前透视结果（UTF-8 BOM CSV），底表使用可读账户名与归档日期版次，透视表保持数值列纯净并将估算状态拆至独立状态列，可直接求和与制图。
- **来年迁移与容灾**：点击侧栏「备份与恢复」，通过 SQLite `VACUUM INTO` 生成包含 WAL 活动日志的一致性 `.db` 快照，并在导出副本中**自动剥离明文大模型 API Key 与登录会话**；恢复前自动校验完整性、保留当前副本并无缝同步会话状态。

## 目录结构

```text
.github/workflows/    GitHub Actions 手动触发多架构镜像构建并推送至 GHCR（publish-ghcr.yml）
cmd/lazyfin/          单容器 HTTP 服务入口、CLI 密码重置与 go:embed 嵌入前端
internal/review/      定点金额/汇率换算、防重复加总、年度汇总、双口径同比、透视聚合、方案试算与 CSV 导出
internal/store/       纯 Go SQLite 仓储、版本化迁移、日期版次归档、单用户鉴权与脱敏一致性备份
internal/fx/          公共汇率拉取（支持历史年份年末收盘汇率与最新汇率）
internal/agent/       正方/反方/决策三角色团队编排、内置提示词、精简 OpenAI Chat/Responses 客户端与校验
internal/httpapi/     net/http 路由、SSE 实时发言流、单用户会话鉴权、同源防跨站校验与脱敏日志
web/                  TypeScript + Vite + React 界面（慵懒金鱼 Logo、深浅双主题、桌面端与移动端自适应）
desktop/              预留用于后续 MyGo WebView 桌面入口
Dockerfile            多阶段轻量非 root 多架构镜像构建（linux/amd64, linux/arm64）
compose.yaml          单服务、单数据卷本地/自托管部署配置
```

## 本地开发与测试

```sh
# 运行后端全部单元与端到端集成测试
go test -v ./...

# 构建前端并同步嵌入目录
cd web && npm install && npm run build:embed
```

## 许可证

本项目采用 [WTFPL](LICENSE)（Do What The Fuck You Want To Public License, Version 2）许可。
