# BSC BNB / Token Sweep 新区块监听器

通过 WebSocket RPC 的 `eth_subscribe: newHeads` 订阅 BSC 新区块，并监听 `SWEEP_ADDRESSES` 中的地址。每收到一个新区块，程序按该区块高度读取余额和报价；当资产达到以下门槛时，relayer 会向该地址调用对应的 sweep 方法：

- BNB：余额严格大于 `0.000012 BNB` 时调用 `sweepBNB(collector)`。
- Token：整个 token 余额通过 PancakeSwap V2 Router 报价严格大于 `0.01 USDT` 时进入本区块的 sweep 列表。报价同时尝试 `Token → USDT` 与 `Token → WBNB → USDT`，使用较高的可用报价；USDT 本身直接按余额判断。

同一地址在一个区块内只有一个 token 符合条件时调用 `sweepToken(tokenAddress, collector)`；有两个或更多 token 符合条件时合并调用一次 `sweepTokens(tokenAddresses, collector)`。BNB 调用 `sweepBNB(collector)`。`collector` 为收款地址，由 `SWEEP_COLLECTOR` 提供，默认 `0x211f9D2D87A235ec4cE11488E7885517BD02f721`。地址和 token 配置会按输入顺序自动去重。

`sweepTokens` 是原子交易：任一 token 执行失败都会使整批回滚，之前已经执行的转账也会一并回滚。程序会查询批量交易回执；批量发送失败时立即降级为逐个 `sweepToken`，批量交易链上回滚时则在下一个区块逐个重试，以隔离异常 token。

程序会记住已经提交 sweep 的余额，避免交易待确认期间重复发送。同一 token 的价格从门槛以下涨到门槛以上时，即使余额没有变化，也会触发 sweep。PancakeSwap V2 没有可用流动性或报价临时失败时不会 sweep，并会在下个新区块重试查询。

这里的调用目标是 `SWEEP_ADDRESSES` 中的地址。该设计适用于 EIP-7702 委托账户：目标地址上的委托代码负责执行 sweep，`SWEEP_PRIVATE_KEY` 对应的账户必须是合约配置的 `RELAYER`。收款地址不再是合约常量，而是每次调用时由 relayer 通过函数参数传入。

## 环境变量

程序启动时自动加载项目根目录的 `.env`（`godotenv/autoload`），所有配置都通过环境变量提供：

| 变量 | 必填 | 说明 |
|---|---|---|
| `SWEEP_ENABLED` | 否 | `false` 禁用；`true` 强制启用；留空时按 `SWEEP_ADDRESSES` 是否配置自动判断 |
| `SWEEP_ADDRESSES` | 是 | 待监听地址，逗号/空白/换行分隔 |
| `SWEEP_TOKENS` | 否 | 待监听 token 合约地址，逗号/空白/换行分隔；留空只 sweep BNB |
| `SWEEP_PRIVATE_KEY` | 是 | relayer 私钥（hex，可带 `0x` 前缀），只用于签名，不会打印 |
| `SWEEP_RPC` | 否 | BSC WebSocket RPC，默认 `ws://192.168.1.165:8545`，必须支持 `eth_subscribe` |
| `SWEEP_COLLECTOR` | 否 | 收款地址，默认 `0x211f9D2D87A235ec4cE11488E7885517BD02f721` |
| `SWEEP_DRY_RUN` | 否 | `true` 时只打印，不发送交易；默认 `false` |

`sweep/binding.go` 是据此生成的 Go 合约绑定，交易通过 `NewMain`、`SweepBNB`、`SweepToken` 和 `SweepTokens` 发送。

该监听器已并入主程序（`sweep` 包），**不需要单独运行**：启动主程序时，只要 `.env` 中配置了 `SWEEP_ADDRESSES`（或显式设置 `SWEEP_ENABLED=true`），就会在后台随主程序一起启动；未配置时自动跳过，不影响再平衡机器人。`-once` 模式不会启动 sweep。

```sh
# 空跑预览：主程序正常启动，但 sweep 只打印不发交易
SWEEP_DRY_RUN=true go run .

# 实际运行：sweep 与币安再平衡/看板同进程后台运行
go run .

# 后台常驻
go build -o binance-spot .
nohup ./binance-spot >> bot.log 2>&1 &
```

默认 RPC 是 `ws://192.168.1.165:8545`，必须启用 WebSocket 和 `eth_subscribe`。程序只接受 chain ID `56`，即 BSC 主网。订阅成功后会先检查一次当前最新区块，再由每个 `newHeads` 推送触发后续检查。行为说明：

- 余额与 PancakeSwap 报价均按 `latest` 状态查询，不依赖历史状态，普通全节点（状态会被裁剪）即可运行。
- 处理期间若 `newHeads` 积压，会丢弃旧 header 直接处理最新块，避免落后于链头。
- 每个新区块取一次 relayer 的 pending nonce，块内本地递增，避免同一区块内多笔交易 nonce 冲突。
- 交易发送失败时不更新余额快照，下一个新区块会自动重试。
- 交易 gas price 为 0，需要 48club 等支持零 gas 交易的 RPC；普通 RPC 会拒绝这类交易。
- WebSocket 或订阅断开后，程序等待 3 秒重建连接并重新订阅；余额快照和防重状态不会丢失。
