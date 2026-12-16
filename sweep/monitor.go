package sweep

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"log"
	"math/big"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/ethclient"
)

const (
	bscChainID        = 56
	defaultRPC        = "ws://192.168.1.165:8545"
	defaultCollector  = "0x211f9D2D87A235ec4cE11488E7885517BD02f721"
	blockCheckTimeout = 30 * time.Second
	reconnectDelay    = 3 * time.Second
	headerBufferSize  = 16
)

var (
	pancakeV2Router = common.HexToAddress("0x10ED43C718714eb63d5aA57B78B54704E256024E")
	wrappedBNB      = common.HexToAddress("0xbb4CdB9CBd36B01bD1cBaEBF2De08d9173bc095c")
	usdt            = common.HexToAddress("0x55d398326f99059fF775485246999027B3197955")

	// 两个门槛都使用严格大于：0.000012 BNB 和 0.01 USDT（BSC USDT 为 18 位精度）。
	minBNBBalance     = big.NewInt(12_000_000_000_000)
	minTokenValueUSDT = new(big.Int).Exp(big.NewInt(10), big.NewInt(16), nil)
)

type monitor struct {
	address         common.Address
	bnb             *big.Int
	tokens          map[common.Address]*big.Int
	tokenAbove      map[common.Address]bool
	submittedTokens map[common.Address]*big.Int
	pendingBatches  map[common.Hash][]sweepCandidate
	forceIndividual map[common.Address]bool
}

type sweepCandidate struct {
	token   common.Address
	balance *big.Int
}

type contractCaller interface {
	CallContract(context.Context, ethereum.CallMsg, *big.Int) ([]byte, error)
}

// ErrNotConfigured 表示没有配置 BSC sweep。
var ErrNotConfigured = errors.New("BSC sweep 未配置")

// Config 是 BSC sweep 监听配置。
type Config struct {
	RPCURL     string
	Collector  common.Address
	Addresses  []common.Address
	Tokens     []common.Address
	PrivateKey *ecdsa.PrivateKey
	DryRun     bool
}

// LoadConfigFromEnv 从 SWEEP_* 环境变量加载配置。
// SWEEP_ENABLED 为 false, 或未配置 SWEEP_ENABLED 且 SWEEP_ADDRESSES 为空时返回 ErrNotConfigured。
func LoadConfigFromEnv() (*Config, error) {
	enabled := strings.TrimSpace(os.Getenv("SWEEP_ADDRESSES")) != ""
	if value := strings.TrimSpace(os.Getenv("SWEEP_ENABLED")); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("SWEEP_ENABLED 必须是 true/false: %w", err)
		}
		if !parsed {
			return nil, ErrNotConfigured
		}
		enabled = true
	}
	if !enabled {
		return nil, ErrNotConfigured
	}

	collectorFlag := envOrDefault("SWEEP_COLLECTOR", defaultCollector)
	if !common.IsHexAddress(collectorFlag) {
		return nil, fmt.Errorf("环境变量 SWEEP_COLLECTOR 不是有效的收款地址")
	}

	addresses, err := parseAddresses("SWEEP_ADDRESSES", os.Getenv("SWEEP_ADDRESSES"))
	if err != nil {
		return nil, err
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("环境变量 SWEEP_ADDRESSES 未配置有效地址")
	}
	tokens, err := parseAddresses("SWEEP_TOKENS", os.Getenv("SWEEP_TOKENS"))
	if err != nil {
		return nil, err
	}
	privateKey, err := parsePrivateKey(os.Getenv("SWEEP_PRIVATE_KEY"))
	if err != nil {
		return nil, err
	}

	dryRun := false
	if value := strings.TrimSpace(os.Getenv("SWEEP_DRY_RUN")); value != "" {
		dryRun, err = strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("SWEEP_DRY_RUN 必须是 true/false: %w", err)
		}
	}

	return &Config{
		RPCURL:     envOrDefault("SWEEP_RPC", defaultRPC),
		Collector:  common.HexToAddress(collectorFlag),
		Addresses:  addresses,
		Tokens:     tokens,
		PrivateKey: privateKey,
		DryRun:     dryRun,
	}, nil
}

// Run 运行 BSC sweep 监听, 阻塞直到 ctx 被取消。
func Run(ctx context.Context, cfg *Config) error {
	if cfg == nil {
		return fmt.Errorf("sweep 配置为空")
	}

	tokenABI, err := abi.JSON(strings.NewReader(`[{
		"constant":true,"inputs":[{"name":"account","type":"address"}],
		"name":"balanceOf","outputs":[{"name":"","type":"uint256"}],"type":"function"
	}]`))
	if err != nil {
		return fmt.Errorf("解析 USDT ABI 失败: %w", err)
	}
	routerABI, err := abi.JSON(strings.NewReader(`[{
		"inputs":[{"internalType":"uint256","name":"amountIn","type":"uint256"},{"internalType":"address[]","name":"path","type":"address[]"}],
		"name":"getAmountsOut","outputs":[{"internalType":"uint256[]","name":"amounts","type":"uint256[]"}],"stateMutability":"view","type":"function"
	}]`))
	if err != nil {
		return fmt.Errorf("解析 PancakeSwap V2 Router ABI 失败: %w", err)
	}

	// 初始快照置零，首轮检查会自动 sweep 全部达到门槛的资产。
	monitors := make([]monitor, 0, len(cfg.Addresses))
	for _, address := range cfg.Addresses {
		tokenBalances := make(map[common.Address]*big.Int, len(cfg.Tokens))
		tokenAbove := make(map[common.Address]bool, len(cfg.Tokens))
		submittedTokens := make(map[common.Address]*big.Int, len(cfg.Tokens))
		for _, token := range cfg.Tokens {
			tokenBalances[token] = big.NewInt(0)
			tokenAbove[token] = false
		}
		monitors = append(monitors, monitor{
			address:         address,
			bnb:             big.NewInt(0),
			tokens:          tokenBalances,
			tokenAbove:      tokenAbove,
			submittedTokens: submittedTokens,
			pendingBatches:  make(map[common.Hash][]sweepCandidate),
			forceIndividual: make(map[common.Address]bool),
		})
	}

	relayer := crypto.PubkeyToAddress(cfg.PrivateKey.PublicKey)
	chainID := big.NewInt(bscChainID)
	if len(cfg.Tokens) == 0 {
		log.Printf("SWEEP_TOKENS 未配置, 只监听 BNB")
	}
	log.Printf("BSC sweep 监听已启动: rpc=%s relayer=%s collector=%s addresses=%d tokens=%d dry_run=%v",
		cfg.RPCURL, relayer.Hex(), cfg.Collector.Hex(), len(monitors), len(cfg.Tokens), cfg.DryRun)

	for {
		err := subscribeAndMonitor(ctx, cfg.RPCURL, tokenABI, routerABI, chainID, cfg.PrivateKey, monitors, cfg.Tokens, cfg.Collector, cfg.DryRun)
		if ctx.Err() != nil {
			return nil
		}
		log.Printf("新区块订阅中断: %v；%s 后重连", err, reconnectDelay)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(reconnectDelay):
		}
	}
}

func subscribeAndMonitor(ctx context.Context, rpcURL string, tokenABI, routerABI abi.ABI, chainID *big.Int, privateKey *ecdsa.PrivateKey, monitors []monitor, tokens []common.Address, collector common.Address, dryRun bool) error {
	client, err := connect(ctx, rpcURL)
	if err != nil {
		return err
	}
	defer client.Close()

	headers := make(chan *types.Header, headerBufferSize)
	subscription, err := client.SubscribeNewHead(ctx, headers)
	if err != nil {
		return fmt.Errorf("订阅 newHeads 失败: %w", err)
	}
	defer subscription.Unsubscribe()

	latest, err := client.HeaderByNumber(ctx, nil)
	if err != nil {
		return fmt.Errorf("读取最新区块头失败: %w", err)
	}
	log.Printf("已订阅 newHeads，当前区块=%s", latest.Number)
	lastNumber, lastHash := processHeader(ctx, client, latest, tokenABI, routerABI, chainID, privateKey, monitors, tokens, collector, dryRun)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err, ok := <-subscription.Err():
			if !ok || err == nil {
				return fmt.Errorf("newHeads 订阅已关闭")
			}
			return fmt.Errorf("newHeads 订阅错误: %w", err)
		case header, ok := <-headers:
			if !ok {
				return fmt.Errorf("newHeads 区块通道已关闭")
			}
			// 处理期间可能积压了多个新块, 直接跳到最新的一个, 避免越落越后。
			header = drainLatestHeader(headers, header)
			if !shouldProcessHeader(header, lastNumber, lastHash) {
				continue
			}
			lastNumber, lastHash = processHeader(ctx, client, header, tokenABI, routerABI, chainID, privateKey, monitors, tokens, collector, dryRun)
		}
	}
}

// drainLatestHeader 丢弃 channel 中积压的旧 header, 只保留最新的一个。
func drainLatestHeader(headers <-chan *types.Header, first *types.Header) *types.Header {
	latest := first
	for {
		select {
		case header, ok := <-headers:
			if !ok {
				return latest
			}
			if header != nil {
				latest = header
			}
		default:
			return latest
		}
	}
}

func shouldProcessHeader(header *types.Header, lastNumber *big.Int, lastHash common.Hash) bool {
	if header == nil || header.Number == nil {
		return false
	}
	if lastNumber == nil {
		return true
	}
	comparison := header.Number.Cmp(lastNumber)
	return comparison > 0 || (comparison == 0 && header.Hash() != lastHash)
}

func processHeader(ctx context.Context, client *ethclient.Client, header *types.Header, tokenABI, routerABI abi.ABI, chainID *big.Int, privateKey *ecdsa.PrivateKey, monitors []monitor, tokens []common.Address, collector common.Address, dryRun bool) (*big.Int, common.Hash) {
	blockNumber := new(big.Int).Set(header.Number)
	blockHash := header.Hash()
	checkCtx, cancel := context.WithTimeout(ctx, blockCheckTimeout)
	defer cancel()
	if err := checkBlock(checkCtx, client, tokenABI, routerABI, chainID, privateKey, monitors, tokens, collector, dryRun); err != nil {
		log.Printf("区块 %s 检查失败: %v", blockNumber, err)
	}
	return blockNumber, blockHash
}

func connect(ctx context.Context, rpcURL string) (*ethclient.Client, error) {
	client, err := ethclient.DialContext(ctx, rpcURL)
	if err != nil {
		return nil, fmt.Errorf("连接 RPC 失败: %w", err)
	}
	chainID, err := client.ChainID(ctx)
	if err != nil {
		client.Close()
		return nil, fmt.Errorf("获取 chain ID 失败: %w", err)
	}
	if chainID.Cmp(big.NewInt(bscChainID)) != 0 {
		client.Close()
		return nil, fmt.Errorf("RPC 不是 BSC 主网，chain ID=%s，期望=%d", chainID, bscChainID)
	}
	return client, nil
}

func checkBlock(ctx context.Context, client *ethclient.Client, tokenABI, routerABI abi.ABI, chainID *big.Int, privateKey *ecdsa.PrivateKey, monitors []monitor, tokens []common.Address, collector common.Address, dryRun bool) error {
	relayer := crypto.PubkeyToAddress(privateKey.PublicKey)
	// 每个新区块取一次 pending nonce，块内本地递增，避免连续交易 nonce 冲突。
	nonce, err := client.PendingNonceAt(ctx, relayer)
	if err != nil {
		return fmt.Errorf("获取 nonce: %w", err)
	}
	var firstErr error
	for index := range monitors {
		item := &monitors[index]
		resolvePendingBatches(ctx, client, item)
		current, err := readBalances(ctx, client, tokenABI, item.address, tokens)
		if err != nil {
			log.Printf("读取 %s 余额失败: %v", item.address.Hex(), err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if current.bnb.Cmp(item.bnb) != 0 && exceedsThreshold(current.bnb, minBNBBalance) {
			// sweep 失败时保留旧快照，下一轮余额仍视为有变化并重试
			if _, err := doSweep(ctx, chainID, privateKey, nonce, item.address, collector, "sweepBNB", nil, dryRun); err != nil {
				log.Printf("%s BNB sweep 失败: %v", item.address.Hex(), err)
			} else {
				item.bnb = current.bnb
				if !dryRun {
					nonce++
				}
			}
		} else {
			item.bnb = current.bnb
		}
		candidates := make([]sweepCandidate, 0, len(tokens))
		for _, token := range tokens {
			balance := current.tokens[token]
			if balance.Sign() == 0 {
				item.tokens[token] = balance
				item.tokenAbove[token] = false
				delete(item.submittedTokens, token)
				delete(item.forceIndividual, token)
				continue
			}
			submittedBalance := item.submittedTokens[token]
			if submittedBalance != nil && balance.Cmp(submittedBalance) != 0 {
				delete(item.submittedTokens, token)
				submittedBalance = nil
			}
			valueUSDT, err := quoteTokenValueUSDT(ctx, client, routerABI, token, balance)
			if err != nil {
				// 不更新该 token 的快照，使没有报价或临时 RPC 失败的资产在下一轮继续尝试。
				log.Printf("%s token=%s 查询 PancakeSwap V2 价格失败: %v", item.address.Hex(), token.Hex(), err)
				continue
			}
			above := exceedsThreshold(valueUSDT, minTokenValueUSDT)
			if shouldSweepToken(balance, item.tokens[token], submittedBalance, above, item.tokenAbove[token]) {
				candidates = append(candidates, sweepCandidate{token: token, balance: new(big.Int).Set(balance)})
				continue
			}
			item.tokens[token] = balance
			item.tokenAbove[token] = above
		}

		if len(candidates) == 0 {
			continue
		}
		if !shouldSubmitBatch(item, candidates) {
			nonce = submitCandidatesIndividually(ctx, chainID, privateKey, nonce, item, candidates, collector, dryRun)
			continue
		}

		batchTokens := make([]common.Address, len(candidates))
		for candidateIndex, candidate := range candidates {
			batchTokens[candidateIndex] = candidate.token
		}
		tx, err := doSweep(ctx, chainID, privateKey, nonce, item.address, collector, "sweepTokens", batchTokens, dryRun)
		if err != nil {
			log.Printf("%s sweepTokens 批量发送失败: %v；降级为逐个 sweepToken", item.address.Hex(), err)
			for _, candidate := range candidates {
				item.forceIndividual[candidate.token] = true
			}
			nonce = submitCandidatesIndividually(ctx, chainID, privateKey, nonce, item, candidates, collector, dryRun)
			continue
		}
		if !dryRun {
			nonce++
		}
		markCandidatesSubmitted(item, candidates)
		if tx != nil {
			item.pendingBatches[tx.Hash()] = cloneCandidates(candidates)
		}
	}
	return firstErr
}

func shouldSubmitBatch(item *monitor, candidates []sweepCandidate) bool {
	if len(candidates) < 2 {
		return false
	}
	for _, candidate := range candidates {
		if item.forceIndividual[candidate.token] {
			return false
		}
	}
	return true
}

func submitCandidatesIndividually(ctx context.Context, chainID *big.Int, privateKey *ecdsa.PrivateKey, nonce uint64, item *monitor, candidates []sweepCandidate, collector common.Address, dryRun bool) uint64 {
	for _, candidate := range candidates {
		_, err := doSweep(ctx, chainID, privateKey, nonce, item.address, collector, "sweepToken", []common.Address{candidate.token}, dryRun)
		if err != nil {
			log.Printf("%s token=%s sweepToken 失败: %v", item.address.Hex(), candidate.token.Hex(), err)
			continue
		}
		markCandidatesSubmitted(item, []sweepCandidate{candidate})
		delete(item.forceIndividual, candidate.token)
		if !dryRun {
			nonce++
		}
	}
	return nonce
}

func markCandidatesSubmitted(item *monitor, candidates []sweepCandidate) {
	for _, candidate := range candidates {
		item.tokens[candidate.token] = new(big.Int).Set(candidate.balance)
		item.tokenAbove[candidate.token] = true
		item.submittedTokens[candidate.token] = new(big.Int).Set(candidate.balance)
	}
}

func cloneCandidates(candidates []sweepCandidate) []sweepCandidate {
	cloned := make([]sweepCandidate, len(candidates))
	for index, candidate := range candidates {
		cloned[index] = sweepCandidate{token: candidate.token, balance: new(big.Int).Set(candidate.balance)}
	}
	return cloned
}

func resolvePendingBatches(ctx context.Context, client *ethclient.Client, item *monitor) {
	for txHash, candidates := range item.pendingBatches {
		receipt, err := client.TransactionReceipt(ctx, txHash)
		if errors.Is(err, ethereum.NotFound) {
			continue
		}
		if err != nil {
			log.Printf("%s 查询 sweepTokens 回执 tx=%s 失败: %v", item.address.Hex(), txHash.Hex(), err)
			continue
		}
		delete(item.pendingBatches, txHash)
		if receipt.Status == types.ReceiptStatusSuccessful {
			log.Printf("%s sweepTokens 已确认 tx=%s tokens=%d", item.address.Hex(), txHash.Hex(), len(candidates))
			continue
		}
		log.Printf("%s sweepTokens 链上执行失败 tx=%s；下个区块降级为逐个 sweepToken", item.address.Hex(), txHash.Hex())
		markBatchReverted(item, candidates)
	}
}

func markBatchReverted(item *monitor, candidates []sweepCandidate) {
	for _, candidate := range candidates {
		submittedBalance := item.submittedTokens[candidate.token]
		if submittedBalance == nil || submittedBalance.Cmp(candidate.balance) != 0 {
			continue
		}
		delete(item.submittedTokens, candidate.token)
		item.tokenAbove[candidate.token] = false
		item.forceIndividual[candidate.token] = true
	}
}

func exceedsThreshold(value, threshold *big.Int) bool {
	return value.Cmp(threshold) > 0
}

func shouldSweepToken(balance, previousBalance, submittedBalance *big.Int, above, previousAbove bool) bool {
	if !above || (submittedBalance != nil && balance.Cmp(submittedBalance) == 0) {
		return false
	}
	return balance.Cmp(previousBalance) != 0 || !previousAbove
}

// quoteTokenValueUSDT 使用 PancakeSwap V2 Router 对整个 token 余额报价。
// 同时尝试直连 USDT 和经 WBNB 的路径，选择可用路径中的最高 USDT 输出。
func quoteTokenValueUSDT(ctx context.Context, caller contractCaller, routerABI abi.ABI, token common.Address, balance *big.Int) (*big.Int, error) {
	if token == usdt {
		return new(big.Int).Set(balance), nil
	}

	paths := [][]common.Address{{token, usdt}}
	if token != wrappedBNB {
		paths = append(paths, []common.Address{token, wrappedBNB, usdt})
	}

	var best *big.Int
	var routeErrors []string
	for _, path := range paths {
		amount, err := quotePancakeV2Path(ctx, caller, routerABI, balance, path)
		if err != nil {
			routeErrors = append(routeErrors, fmt.Sprintf("%s: %v", formatPath(path), err))
			continue
		}
		if best == nil || amount.Cmp(best) > 0 {
			best = amount
		}
	}
	if best == nil {
		return nil, fmt.Errorf("所有报价路径均失败 (%s)", strings.Join(routeErrors, "; "))
	}
	return best, nil
}

func quotePancakeV2Path(ctx context.Context, caller contractCaller, routerABI abi.ABI, amountIn *big.Int, path []common.Address) (*big.Int, error) {
	data, err := routerABI.Pack("getAmountsOut", amountIn, path)
	if err != nil {
		return nil, fmt.Errorf("编码 getAmountsOut: %w", err)
	}
	result, err := caller.CallContract(ctx, ethereum.CallMsg{To: ptr(pancakeV2Router), Data: data}, nil)
	if err != nil {
		return nil, err
	}
	values, err := routerABI.Unpack("getAmountsOut", result)
	if err != nil {
		return nil, fmt.Errorf("解析 getAmountsOut: %w", err)
	}
	if len(values) != 1 {
		return nil, fmt.Errorf("getAmountsOut 返回 %d 个值", len(values))
	}
	amounts, ok := values[0].([]*big.Int)
	if !ok {
		return nil, fmt.Errorf("getAmountsOut 返回值类型错误: %T", values[0])
	}
	if len(amounts) != len(path) || len(amounts) == 0 {
		return nil, fmt.Errorf("getAmountsOut 返回 %d 个金额，路径长度为 %d", len(amounts), len(path))
	}
	return new(big.Int).Set(amounts[len(amounts)-1]), nil
}

func formatPath(path []common.Address) string {
	parts := make([]string, len(path))
	for index, address := range path {
		parts[index] = address.Hex()
	}
	return strings.Join(parts, " -> ")
}

func doSweep(ctx context.Context, chainID *big.Int, privateKey *ecdsa.PrivateKey, nonce uint64, source, collector common.Address, method string, args []common.Address, dryRun bool) (*types.Transaction, error) {
	if dryRun {
		fmt.Printf("dry-run: 准备调用 %s，source=%s collector=%s tokens=%d\n", method, source.Hex(), collector.Hex(), len(args))
		return nil, nil
	}
	tx_client, err := ethclient.DialContext(ctx, "wss://hua.rpc.48.club/ws/")
	if err != nil {
		return nil, fmt.Errorf("连接 RPC 失败: %w", err)
	}
	defer tx_client.Close()
	sweepInstance, err := NewMain(source, tx_client)
	if err != nil {
		return nil, fmt.Errorf("创建 sweep 绑定: %w", err)
	}
	relayer := crypto.PubkeyToAddress(privateKey.PublicKey)
	signer := func(address common.Address, tx *types.Transaction) (*types.Transaction, error) {
		if address != relayer {
			return nil, fmt.Errorf("拒绝为非 relayer 地址签名: %s", address.Hex())
		}
		return types.SignTx(tx, types.LatestSignerForChainID(chainID), privateKey)
	}
	opts := &bind.TransactOpts{
		From:     relayer,
		Nonce:    new(big.Int).SetUint64(nonce),
		Signer:   signer,
		GasPrice: big.NewInt(0),
		Context:  ctx,
	}

	var tx *types.Transaction
	switch method {
	case "sweepBNB":
		tx, err = sweepInstance.SweepBNB(opts, collector)
	case "sweepToken":
		if len(args) != 1 {
			return nil, fmt.Errorf("sweepToken 需要 1 个 token 地址，实际为 %d", len(args))
		}
		tx, err = sweepInstance.SweepToken(opts, args[0], collector)
	case "sweepTokens":
		if len(args) < 2 {
			return nil, fmt.Errorf("sweepTokens 至少需要 2 个 token 地址，实际为 %d", len(args))
		}
		tx, err = sweepInstance.SweepTokens(opts, args, collector)
	default:
		return nil, fmt.Errorf("不支持的 sweep 方法: %s", method)
	}
	if err != nil {
		return nil, fmt.Errorf("调用 %s: %w", method, err)
	}
	fmt.Printf("已发送 %s source=%s tx=%s\n", method, source.Hex(), tx.Hash().Hex())
	return tx, nil
}

// readBalances 读取最新区块状态(latest); 不依赖历史状态, 普通裁剪节点也可用。
func readBalances(ctx context.Context, client *ethclient.Client, tokenABI abi.ABI, address common.Address, tokens []common.Address) (monitor, error) {
	bnb, err := client.BalanceAt(ctx, address, nil)
	if err != nil {
		return monitor{}, err
	}
	tokenBalances := make(map[common.Address]*big.Int, len(tokens))
	for _, token := range tokens {
		data, err := tokenABI.Pack("balanceOf", address)
		if err != nil {
			return monitor{}, err
		}
		result, err := client.CallContract(ctx, ethereum.CallMsg{To: ptr(token), Data: data}, nil)
		if err != nil {
			return monitor{}, fmt.Errorf("读取 token=%s 余额失败: %w", token.Hex(), err)
		}
		values, err := tokenABI.Unpack("balanceOf", result)
		if err != nil {
			return monitor{}, fmt.Errorf("解析 token=%s balanceOf 返回值失败: %w", token.Hex(), err)
		}
		if len(values) != 1 {
			return monitor{}, fmt.Errorf("解析 token=%s balanceOf 返回值失败: 返回 %d 个值", token.Hex(), len(values))
		}
		tokenBalance, ok := values[0].(*big.Int)
		if !ok {
			return monitor{}, fmt.Errorf("token=%s balanceOf 返回值类型错误: %T", token.Hex(), values[0])
		}
		tokenBalances[token] = tokenBalance
	}
	return monitor{address: address, bnb: bnb, tokens: tokenBalances}, nil
}

func ptr(address common.Address) *common.Address { return &address }

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// parseAddresses 解析逗号/空白分隔的地址列表, 自动去重。
func parseAddresses(envName, value string) ([]common.Address, error) {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t'
	})

	result := make([]common.Address, 0, len(fields))
	seen := make(map[common.Address]struct{}, len(fields))
	for index, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		if !common.IsHexAddress(field) {
			return nil, fmt.Errorf("%s 第 %d 项不是有效地址: %q", envName, index+1, field)
		}
		address := common.HexToAddress(field)
		if _, exists := seen[address]; exists {
			continue
		}
		seen[address] = struct{}{}
		result = append(result, address)
	}
	return result, nil
}

func parsePrivateKey(value string) (*ecdsa.PrivateKey, error) {
	fields := strings.Fields(value)
	if len(fields) != 1 {
		return nil, fmt.Errorf("环境变量 SWEEP_PRIVATE_KEY 必须只包含一个私钥")
	}
	raw := strings.TrimPrefix(fields[0], "0x")
	raw = strings.TrimPrefix(raw, "0X")
	key, err := crypto.HexToECDSA(raw)
	if err != nil {
		return nil, fmt.Errorf("解析 SWEEP_PRIVATE_KEY 失败: %w", err)
	}
	return key, nil
}
