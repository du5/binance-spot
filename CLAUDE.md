# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## 项目说明

币安现货组合再平衡机器人。按配置文件中的目标权重，默认在每月 2 号 00:00 UTC 执行一次再平衡：先卖出超配资产，再用卖出所得买入低配资产。另外每天 00:00 UTC 检查一次配置资产的实际占比与目标占比，任一资产偏离超过 `deviation_threshold`（默认 5 个百分点）时触发一次全组合再平衡。USDT 可作为现金资产参与比例。所有交易走 `<基础资产>USDT` 交易对，使用 **LIMIT + IOC** 限价单（限价设在滑点边界），下单前查询订单薄深度。使用真实资金，没有 dry-run。

## 常用命令

```bash
cp config/config.json.example config/config.json   # 首次运行; config.json 已被 gitignore
go build ./...
go run .                              # 常驻, 默认读取 config/config.json; 看板默认 http://localhost:8080
go run . -once                        # 立即执行一次后退出, 用于手动验证 (不启动看板, 但会写库)
go test ./...
go test ./spot -run TestRebalanceSellsBeforeBuying -v   # 运行单个测试
go vet ./...

# 生成 Ed25519 API 密钥对 (私钥写入 ed25519-private.pem, 公钥粘贴到币安)
go run ./cmd/ed25519keygen

# 清仓: 把所有可用资产卖出为 USDT (独立命令, 会真实下单)
go run ./cmd/liquidate -dry-run    # 只预览将卖出的资产
go run ./cmd/liquidate             # 执行清仓

# BSC 钱包扫描 + sweep (独立常驻命令; 配置来自 .env 的 SWEEP_* 变量)
SWEEP_DRY_RUN=true go run ./cmd/sweep   # 只打印满足门槛的 sweep, 不发交易
go run ./cmd/sweep                      # 实际发送零 gas 交易
```

- 密钥通过环境变量配置，`.env` 由 `godotenv/autoload` 自动加载（模板见 `.env.example`）：
  - `API_KEY`：币安 API Key
  - `SECRET_KEY_FILE`：Ed25519/RSA 私钥 PEM 文件路径（推荐；币安推荐 Ed25519）
  - `SECRET_KEY`：HMAC secret 或内联 PEM 私钥
  - `KEY_TYPE`：`ed25519` / `rsa` / `hmac`；留空时根据私钥格式自动识别
- 生成 Ed25519 密钥：`go run ./cmd/ed25519keygen`，把输出的公钥粘贴到币安 API Key 创建页（类型选 Ed25519），私钥文件不要提交到版本库。
- BSC sweep 使用独立的 `SWEEP_*` 环境变量（见 `cmd/sweep/README.md`），同样从 `.env` 自动加载。
- 启动时会调用钱包余额接口和服务器时间同步接口做连通性校验，失败直接退出。

## 架构

- [main.go](main.go) — 读取配置、创建客户端，按 `-once` 选择立即执行一次或注册 cron。cron 固定 UTC 时区；默认 `0 0 2 * *` 即每月 2 号 00:00，`SkipIfStillRunning` 防止上一轮未结束时重入。非 `-once` 模式下启动 `startAllocationMonitor`：按 `deviation_check_schedule`（cron，UTC，默认 `0 0 * * *` 即每天 00:00）查询一次快照并推送到 Web 看板；`deviation_threshold > 0` 且最大偏离超过阈值时调用 `Rebalance`。启动时会额外做一次**只读**检查用于填充看板，不触发再平衡。触发后保持"已触发"状态，直到某次检查回落到阈值以内才重新启用，避免持续偏离时重复下单。月度 cron 与每日检查共享 `tradeCoordinator`：互斥串行执行，且任意一方在最近 10 分钟内完成过再平衡时另一方会跳过，因此 2 号 00:00 两者同时触发时最多执行一次全组合再平衡。每日检查还会用 `monthlyDue` 判断当前分钟是否命中月度 `schedule`，命中时直接执行月度再平衡逻辑并跳过阈值判断，从而保证无论两个 goroutine 谁先运行，实际执行的都是月度 `schedule` 的再平衡。每次再平衡结束后都会重新生成并推送配置快照。
- [config/](config/) — 运行时读取 JSON（非 embed）。校验 `max_slippage ∈ (0,1)`、`ratios` 非空且每个权重 > 0；资产名统一转大写；`ratios` 填基础资产（如 `BTC`），可包含 `USDT`（作为现金资产按 1:1 计价）；不接受形如 `BTCUSDT` 的交易对。`schedule` 是 cron 表达式；`db_path` 默认 `rebalance.db`；`listen_addr` 默认 `:8080`。`deviation_threshold` 是触发全组合再平衡的最大权重偏离（百分点，0 表示关闭）；`deviation_check_schedule` 是检查 cron（UTC，默认 `0 0 * * *`）。
- [spot/rebalance.go](spot/rebalance.go) — 再平衡主流程：
  1. 拉取 exchangeInfo、买一/卖一价、账户余额；
  2. 用中间价 `(bid+ask)/2` 计算各配置资产当前价值（配置了 USDT 时按 1:1 计入组合总值），`ratios` 按总和（含 USDT 权重）归一化得到目标价值；
  3. 生成卖出/买入计划（超配卖出，低配买入）；
  4. **先顺序执行全部卖出**；
  5. 重新查询 USDT 余额计算买入预算：配置了 USDT 时，预算 = max(0, 卖出后 USDT 总额 − USDT 目标价值)，且不超过可用 USDT 与买入总缺口；未配置 USDT 时只花本轮卖出新增的 USDT；
  6. 按各资产缺口比例分配预算并买入。
- 滑点保护与下单：每笔下单前获取最新订单薄（优先 WSS 20 档缓存，过期或失败回退 REST `/api/v3/depth`，`limit=depth_limit`）。卖单限价 = 最佳买价 × (1−`max_slippage`)，按 `tickSize` **向上取整**；买单限价 = 最佳卖价 × (1+`max_slippage`)，按 `tickSize` **向下取整**。只用限价内深度计算数量，以 `timeInForce=IOC` 下单，成交价不会劣于限价；IOC 未成交部分自动撤销。被截断或部分成交后等待 1 秒重新查询最新深度继续执行（买卖相同，单计划最多 60 轮）；剩余低于 `minQty` / `minNotional` 或达到轮数上限时结束，留待下次再平衡。
- 交易所规则：统一使用限价单，数量约束取 `LOT_SIZE` 的 `stepSize`/`minQty`/`maxQty`（`MARKET_LOT_SIZE` 不再使用），价格按 `PRICE_FILTER.tickSize` 取整；`minNotional` 取 `NOTIONAL`/`MIN_NOTIONAL` 中较大值，并按限价 × 数量校验；限价单不支持 `quoteOrderQty`，买入按数量下单且数量受剩余预算约束；冻结余额计入估值但不能卖出。
- 行情来源：再平衡开始时按交易对订阅 `<symbol>@depth20@100ms` WSS 部分深度，本地缓存最新盘口；买一/卖一与下单前深度优先用缓存，快照超过 3 秒未更新或订阅失败/超时（5 秒）则回退 REST（`depth_limit` 仅作用于回退）。`exchangeInfo`、账户余额、下单仍走 REST（无 WS 等价接口或收益不足）。订阅在本次再平衡结束后关闭，不会常驻。
- [spot/client.go](spot/client.go) — 密钥读取与签名类型识别（HMAC/RSA/Ed25519，初始化时设置 `Client.KeyType`）、连通性校验、服务器时间同步；`tradeMu` 保证交易串行；`SetRecorder` 注入持久化记录器。
- [spot/market.go](spot/market.go) — 再平衡期间的 WSS 部分深度缓存（20 档、100ms），供估值与滑点检查使用。
- [spot/deviation.go](spot/deviation.go) — `ComputeAllocation` 用 REST 拉取持仓与买一/卖一价，生成资产配置表并计算配置资产（含 USDT 现金仓位）当前占比与目标占比的最大绝对偏离（百分点）；不启动 WSS，供每日阈值检查和 Web 看板使用。
- [store/](store/) — SQLite 持久化（`modernc.org/sqlite`，纯 Go，无需 CGO）。每次再平衡写入 `rebalances`（汇总）、`rebalance_positions`（持仓快照）、`orders`（实际提交的订单）三张表；通过 `store.Recorder` 接口由 spot 包调用。数据库路径由 `db_path` 配置，已加入 `.gitignore`。
- [web/](web/) — 内嵌单页看板 `index.html`（`go:embed`）。`GET /api/rebalances` 返回全部再平衡数据（含持仓与订单）；`GET /api/allocation` 返回定时持仓检查生成的最新资产配置快照（目标/当前权重、偏离、价格、金额、买卖方向），首次检查前返回 503；`GET /` 返回看板页面。看板服务与交易共用同一进程，默认监听 `:8080`；绑定所有网卡，公网部署时应改为 `127.0.0.1:8080` 或在前置反向代理上做鉴权。
- [cmd/liquidate/](cmd/liquidate/) — 独立清仓命令，调用 `spot.LiquidateAll`：卖出所有可用余额且有 `TRADING` 状态 `<资产>USDT` 交易对的资产。沿用 LIMIT + IOC、滑点边界、1 秒续单逻辑；冻结余额、无 USDT 交易对、低于交易所最小值的资产会被跳过。`-dry-run` 只预览不下单。清仓目前只写日志，不写入再平衡数据库；不要与主程序同时运行。
- [cmd/sweep/](cmd/sweep/) — BSC EIP-7702 零 gas sweep 监听器（独立常驻进程）。订阅 `newHeads`，按 `SWEEP_ADDRESSES` 中的地址读取 BNB/token 余额，达到门槛时通过 `SWEEP_PRIVATE_KEY`（relayer）调用委托合约的 `sweepBNB` / `sweepToken(s)`，把资金转到 `SWEEP_COLLECTOR`。全部配置来自环境变量（`SWEEP_ADDRESSES` / `SWEEP_TOKENS` / `SWEEP_PRIVATE_KEY` / `SWEEP_RPC` / `SWEEP_COLLECTOR` / `SWEEP_DRY_RUN`），并由 `godotenv/autoload` 自动加载 `.env`。主程序不会自动启动它，需要单独后台运行（`nohup` 或 systemd）。
- [tools/](tools/) — 按步进/精度向下取整与安全格式化下单参数。

## 测试模式

[spot/rebalance_test.go](spot/rebalance_test.go) 用 `httptest` 模拟币安接口：把 `client.BaseURL` 和 `client.HTTPClient` 指向测试服务器即可，覆盖"先卖后买、忽略未配置资产"的完整流程。纯逻辑（`buildPlans`、`sellableWithinSlippage`、`buyableWithinSlippage`、取整函数）直接单测，无需 mock。测试不会访问真实 API。

## 约定

- 代码注释与日志使用中文；提交信息沿用中文风格。
