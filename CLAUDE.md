# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## 项目说明

币安现货组合再平衡机器人。按配置文件中的目标权重，默认在每月 2 号 00:00 UTC 执行一次再平衡：先卖出超配资产，再用卖出所得买入低配资产。USDT 可作为现金资产参与比例。所有交易走 `<基础资产>USDT` 交易对，使用 **LIMIT + IOC** 限价单（限价设在滑点边界），下单前查询订单薄深度。Web 看板通过后端 WebSocket 实时展示持仓占比与偏离。使用真实资金，没有 dry-run。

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

# BSC sweep 已挂在主程序内: 配置 .env 的 SWEEP_* 后随 go run . 自动后台启动
SWEEP_DRY_RUN=true go run .   # 预览: 再平衡/看板正常, sweep 只打印不发交易
```

- 密钥通过环境变量配置，`.env` 由 `godotenv/autoload` 自动加载（模板见 `.env.example`）：
  - `API_KEY`：币安 API Key
  - `SECRET_KEY_FILE`：Ed25519/RSA 私钥 PEM 文件路径（推荐；币安推荐 Ed25519）
  - `SECRET_KEY`：HMAC secret 或内联 PEM 私钥
  - `KEY_TYPE`：`ed25519` / `rsa` / `hmac`；留空时根据私钥格式自动识别
  - `READONLY_API_KEY` / `READONLY_SECRET_KEY_FILE`（或 `READONLY_SECRET_KEY`）/ `READONLY_KEY_TYPE`：看板专用的只读 API Key（推荐在币安只勾选 Enable Reading、关闭交易/提现）；未配置时看板回退主 Key，但本地只读传输限制仍生效
  - `WEB_USERNAME` / `WEB_PASSWORD`：Web 看板 HTTP Basic Auth 凭据；设置后 `/`、`/api/rebalances`、`/ws` 全部要求认证；两者必须同时设置，留空则不启用（启动日志会告警）。Basic Auth 仅 base64 编码，公网必须放在 HTTPS 反向代理或 Cloudflare 后。Basic 认证成功后会下发 30 天有效的签名 HttpOnly Cookie（`binance_spot_auth`），后续 `/kline` 导航、API 与 `/ws` 握手优先使用 Cookie 认证，避免 iOS 浏览器对 WebSocket/新页面导航重复弹出 Basic 登录框；修改 `WEB_PASSWORD` 会使旧 Cookie 自动失效
- 生成 Ed25519 密钥：`go run ./cmd/ed25519keygen`，把输出的公钥粘贴到币安 API Key 创建页（类型选 Ed25519），私钥文件不要提交到版本库。
- BSC sweep 使用独立的 `SWEEP_*` 环境变量（见 `sweep/README.md`），同样从 `.env` 自动加载。主程序非 `-once` 模式下按配置自动在后台启动 sweep（`SWEEP_ENABLED=false` 可禁用，未配置 `SWEEP_ADDRESSES` 时自动跳过）。
- 启动时会调用钱包余额接口和服务器时间同步接口做连通性校验，失败直接退出。

## 架构

- [main.go](main.go) — 读取配置、创建客户端，按 `-once` 选择立即执行一次或注册 cron。cron 固定 UTC 时区；默认 `0 0 2 * *` 即每月 2 号 00:00。`SkipIfStillRunning` 防止上一轮未结束时重入。非 `-once` 模式下同时启动 `live.Service`，并把 `/ws` 挂到 Web 服务的路由上；若配置了 `SWEEP_*` 环境变量，还会在后台 goroutine 中启动 `sweep.Run`；Web 服务入口包了 `readOnlyHTTP` 中间件，仅放行 `GET`/`HEAD`，其余方法一律 405。看板使用独立的只读客户端（`spot.NewReadOnlySpotClient`），交易客户端只交给 cron/再平衡逻辑。
- [config/](config/) — 运行时读取 JSON（非 embed）。校验 `max_slippage ∈ (0,1)`、`ratios` 非空且每个权重 > 0；资产名统一转大写；`ratios` 填基础资产（如 `BTC`），可包含 `USDT`（作为现金资产按 1:1 计价）；不接受形如 `BTCUSDT` 的交易对。`schedule` 是 cron 表达式；`db_path` 默认 `rebalance.db`；`listen_addr` 默认 `:8080`。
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
- [spot/client.go](spot/client.go) — 密钥读取与签名类型识别（HMAC/RSA/Ed25519，初始化时设置 `Client.KeyType`）、连通性校验、服务器时间同步；`tradeMu` 保证交易串行；`SetRecorder` 注入持久化记录器。`NewReadOnlySpotClient` 提供看板专用只读客户端：优先使用 `READONLY_*` 凭证，否则回退主凭证，但 HTTP 传输层只允许 `GET`/`HEAD` 且路径白名单（`/api/v3/account`、`/api/v3/exchangeInfo`、`/api/v3/klines`、`/api/v3/ticker/bookTicker`、`/api/v3/time`），任何下单/撤单/写入请求都会在本地被拒绝。
- [spot/market.go](spot/market.go) — 再平衡期间的 WSS 部分深度缓存（20 档、100ms），供估值与滑点检查使用。
- [store/](store/) — SQLite 持久化（`modernc.org/sqlite`，纯 Go，无需 CGO）。每次再平衡写入 `rebalances`（汇总）、`rebalance_positions`（持仓快照）、`orders`（实际提交的订单）三张表；通过 `store.Recorder` 接口由 spot 包调用。资产 K 线按周期分表存储：`allocation_candles_1s`、`_1m`、`_15m`、`_1h`、`_4h`、`_1d`，每个资产（含 USDT）一行 `symbol`、周期起点 `ts`、权重 OHLC、持仓价值 OHLC、目标权重，以及 `__TOTAL__` 行的组合总资产价值 OHLC（`store.TotalAssetSymbol`）。写入 1 秒表时在同一事务内按 `1s→1m→15m→1h→4h→1d` 链式更新受影响的上级聚合表；旧版单表 `allocation_candles` 在启动时自动重命名为 `allocation_candles_1s` 并一次性回填所有聚合表（通过 `kline_meta` 标记避免重复）。各表按保留时长清理过期数据：1s 7 天、1m 30 天、15m 180 天、1h 730 天、4h/1d 永久保留；清理边界对齐到上一级周期以保证聚合重算安全。数据库路径由 `db_path` 配置，已加入 `.gitignore`。
- [live/](live/) — 看板与 K 线页的实时数据服务。只依赖 `live.BalanceReader` 接口（仅 `Balances` 余额查询，无任何交易方法）；`live.Start` 后即启动**一份共享**的币安 `<symbol>@bookTicker` 组合流订阅并常驻（多个页面连接复用同一订阅，不会重复订阅；无人访问看板时也不停止订阅）；WS 订阅建立后再通过只读 REST `/api/v3/ticker/bookTicker` 补齐初始盘口，并在上次落库时间之后存在空档时通过只读 REST `/api/v3/klines`（1 秒价格 K 线）结合当前余额回填停机期间的资产 K 线（缺失任一资产报价的秒跳过）；首次启动时还会通过币安历史 4h/1d 价格 K 线结合当前余额补全 4h/1d 表的早期历史（最多回填 365 天，任一持仓资产缺少该拍 K 线则跳过，完成标记写入 `kline_meta` 避免重复）。每 30 秒通过只读客户端刷新账户余额，每 500ms 根据最新价格和余额计算资产配置/偏离快照并通过 `/ws` 广播给所有前端（无前端连接时跳过广播，但快照计算与 K 线记录照常进行）。同时把每 500ms 资产配置快照聚合为 1 秒资产 K 线写入 `allocation_candles_1s`：每个资产记录占比 OHLC 与持仓价值 OHLC，另写一行 `__TOTAL__` 记录组合总资产价值 OHLC（`SetCandleWriter` 注入），存储层同步更新各级聚合表；任一资产缺少报价时整轮快照跳过不记录，避免总资产偏低和占比失真。后台维护循环每 10 分钟调用 `PruneAllocationCandles` 按各周期保留时长清理过期数据（启动时也会先清理一次）。`/ws` 只读：忽略前端发来的任何消息。
- [web/](web/) — 内嵌单页看板 `index.html`（`go:embed`）。只依赖 `web.DataReader` 接口（`web.RebalanceReader` 的 `ListRebalances` + `web.CandleReader` 的 `ListAggregatedAllocationCandles`），没有任何数据库写入或交易调用。`GET /api/rebalances` 返回全部再平衡数据（含持仓与订单），`GET /api/kline?metric=weight|value|total&symbol=BTCUSDT&interval=1m&limit=90` 直接从对应的周期分表（`allocation_candles_<周期>`）按主键读取最近的 K 线，支持 `interval=1s/1m/15m/1h/4h/1d`（默认 `1m`，`metric=weight` 为资产占比、`value` 为持仓价值、`total` 为组合总资产，`weight`/`value` 需带 `symbol`），`GET /` 返回看板页面，`GET /kline` 返回独立的实时资产 K 线页面（`kline.html`，支持总资产/资产占比/持仓价值切换，先加载 `/api/kline` 历史，再通过 `/ws` 推送的快照实时更新）；上述路由非 GET/HEAD 均返回 405。页面通过 `/ws`（main 注册、live 包处理）接收实时资产配置/偏离快照，看板用权重条和双向偏离条展示，K 线页复用同一份 `/ws` 快照。`web.BasicAuth` 中间件在配置了 `WEB_USERNAME`/`WEB_PASSWORD` 时覆盖全部路由（含 `/ws`）：请求带有效签名 HttpOnly Cookie 时直接放行，否则校验 Basic 凭据，成功后下发 30 天 Cookie；未认证返回 401 + `WWW-Authenticate: Basic`。这样避免了 iOS 浏览器（WebKit）不复用 Basic 缓存在 `/ws` 握手和 `/kline` 导航时重复弹框的问题；Cookie 在 HTTPS 或 `X-Forwarded-Proto: https` 下带 `Secure` 标记。看板服务与交易共用同一进程，默认监听 `:8080`；绑定所有网卡，公网部署时应改为 `127.0.0.1:8080`，并启用 Basic Auth + HTTPS 反向代理。
- [cmd/liquidate/](cmd/liquidate/) — 独立清仓命令，调用 `spot.LiquidateAll`：卖出所有可用余额且有 `TRADING` 状态 `<资产>USDT` 交易对的资产。沿用 LIMIT + IOC、滑点边界、1 秒续单逻辑；冻结余额、无 USDT 交易对、低于交易所最小值的资产会被跳过。`-dry-run` 只预览不下单。清仓目前只写日志，不写入再平衡数据库；不要与主程序同时运行。
- [sweep/](sweep/) — BSC EIP-7702 零 gas sweep 监听器（已并入主程序，不是独立进程）。`main.go` 在非 `-once` 模式下调用 `sweep.LoadConfigFromEnv`，配置有效则 `go sweep.Run(ctx, cfg)` 后台运行，未配置（`ErrNotConfigured`）则跳过，配置错误则启动失败。订阅 `newHeads`，按 `SWEEP_ADDRESSES` 中的地址读取 BNB/token 余额，达到门槛时通过 `SWEEP_PRIVATE_KEY`（relayer）调用委托合约的 `sweepBNB` / `sweepToken(s)`，把资金转到 `SWEEP_COLLECTOR`。全部配置来自环境变量（`SWEEP_ENABLED` / `SWEEP_ADDRESSES` / `SWEEP_TOKENS` / `SWEEP_PRIVATE_KEY` / `SWEEP_RPC` / `SWEEP_COLLECTOR` / `SWEEP_DRY_RUN`），由主程序通过 `godotenv/autoload` 加载 `.env`。
- [tools/](tools/) — 按步进/精度向下取整与安全格式化下单参数。

## 测试模式

[spot/rebalance_test.go](spot/rebalance_test.go) 用 `httptest` 模拟币安接口：把 `client.BaseURL` 和 `client.HTTPClient` 指向测试服务器即可，覆盖"先卖后买、忽略未配置资产"的完整流程。纯逻辑（`buildPlans`、`sellableWithinSlippage`、`buyableWithinSlippage`、取整函数）直接单测，无需 mock。测试不会访问真实 API。

## 约定

- 代码注释与日志使用中文；提交信息沿用中文风格。
