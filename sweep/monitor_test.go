package sweep

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

type callResult struct {
	data []byte
	err  error
}

type fakeCaller struct {
	results []callResult
	calls   int
}

func (caller *fakeCaller) CallContract(context.Context, ethereum.CallMsg, *big.Int) ([]byte, error) {
	result := caller.results[caller.calls]
	caller.calls++
	return result.data, result.err
}

func testRouterABI(t *testing.T) abi.ABI {
	t.Helper()
	parsed, err := abi.JSON(strings.NewReader(`[{"inputs":[{"name":"amountIn","type":"uint256"},{"name":"path","type":"address[]"}],"name":"getAmountsOut","outputs":[{"name":"amounts","type":"uint256[]"}],"stateMutability":"view","type":"function"}]`))
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func packedAmounts(t *testing.T, routerABI abi.ABI, amounts ...int64) []byte {
	t.Helper()
	values := make([]*big.Int, len(amounts))
	for index, amount := range amounts {
		values[index] = big.NewInt(amount)
	}
	data, err := routerABI.Methods["getAmountsOut"].Outputs.Pack(values)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestThresholdsAreStrict(t *testing.T) {
	if minBNBBalance.String() != "12000000000000" {
		t.Fatalf("BNB threshold=%s", minBNBBalance)
	}
	if minTokenValueUSDT.String() != "10000000000000000" {
		t.Fatalf("USDT threshold=%s", minTokenValueUSDT)
	}
	if exceedsThreshold(new(big.Int).Set(minBNBBalance), minBNBBalance) {
		t.Fatal("等于 BNB 门槛时不应触发")
	}
	if !exceedsThreshold(new(big.Int).Add(minBNBBalance, big.NewInt(1)), minBNBBalance) {
		t.Fatal("大于 BNB 门槛时应触发")
	}
	if exceedsThreshold(new(big.Int).Set(minTokenValueUSDT), minTokenValueUSDT) {
		t.Fatal("等于 USDT 门槛时不应触发")
	}
}

func TestShouldSweepTokenOnBalanceOrPriceTransition(t *testing.T) {
	current := big.NewInt(10)
	if !shouldSweepToken(current, big.NewInt(0), nil, true, false) {
		t.Fatal("首次达到门槛应触发")
	}
	if !shouldSweepToken(current, current, nil, true, false) {
		t.Fatal("价格从门槛下方升至上方应触发")
	}
	if shouldSweepToken(current, current, nil, true, true) {
		t.Fatal("相同余额且持续高于门槛时不应重复触发")
	}
	if shouldSweepToken(current, big.NewInt(0), nil, false, false) {
		t.Fatal("低于门槛时余额变化也不应触发")
	}
	if shouldSweepToken(current, current, new(big.Int).Set(current), true, false) {
		t.Fatal("已提交的相同余额不应因价格再次跨越门槛而重复触发")
	}
}

func TestShouldSubmitBatch(t *testing.T) {
	tokenA := common.HexToAddress("0x0000000000000000000000000000000000000001")
	tokenB := common.HexToAddress("0x0000000000000000000000000000000000000002")
	candidates := []sweepCandidate{
		{token: tokenA, balance: big.NewInt(1)},
		{token: tokenB, balance: big.NewInt(2)},
	}
	item := &monitor{forceIndividual: make(map[common.Address]bool)}
	if shouldSubmitBatch(item, candidates[:1]) {
		t.Fatal("single token should use sweepToken")
	}
	if !shouldSubmitBatch(item, candidates) {
		t.Fatal("multiple tokens should use sweepTokens")
	}
	item.forceIndividual[tokenB] = true
	if shouldSubmitBatch(item, candidates) {
		t.Fatal("reverted batch candidates should fall back to individual sweeps")
	}
}

func TestMarkBatchRevertedForcesIndividualRetry(t *testing.T) {
	token := common.HexToAddress("0x0000000000000000000000000000000000000001")
	balance := big.NewInt(10)
	item := &monitor{
		tokenAbove:      map[common.Address]bool{token: true},
		submittedTokens: map[common.Address]*big.Int{token: new(big.Int).Set(balance)},
		forceIndividual: make(map[common.Address]bool),
	}
	markBatchReverted(item, []sweepCandidate{{token: token, balance: balance}})
	if item.submittedTokens[token] != nil {
		t.Fatal("reverted batch should clear submitted balance")
	}
	if item.tokenAbove[token] {
		t.Fatal("reverted batch should make the unchanged balance eligible again")
	}
	if !item.forceIndividual[token] {
		t.Fatal("reverted batch should force sweepToken fallback")
	}
}

func TestShouldProcessHeader(t *testing.T) {
	previous := &types.Header{Number: big.NewInt(100)}
	lastHash := previous.Hash()
	if shouldProcessHeader(nil, previous.Number, lastHash) {
		t.Fatal("nil header should be ignored")
	}
	if shouldProcessHeader(previous, previous.Number, lastHash) {
		t.Fatal("duplicate header should be ignored")
	}
	older := &types.Header{Number: big.NewInt(99)}
	if shouldProcessHeader(older, previous.Number, lastHash) {
		t.Fatal("older header should be ignored")
	}
	reorg := &types.Header{Number: big.NewInt(100), Extra: []byte("different block")}
	if !shouldProcessHeader(reorg, previous.Number, lastHash) {
		t.Fatal("same-height reorg header should be processed")
	}
	newer := &types.Header{Number: big.NewInt(101)}
	if !shouldProcessHeader(newer, previous.Number, lastHash) {
		t.Fatal("newer header should be processed")
	}
}

func TestDrainLatestHeader(t *testing.T) {
	headers := make(chan *types.Header, 4)
	first := &types.Header{Number: big.NewInt(100)}
	headers <- &types.Header{Number: big.NewInt(101)}
	headers <- &types.Header{Number: big.NewInt(102)}
	headers <- &types.Header{Number: big.NewInt(103)}

	got := drainLatestHeader(headers, first)
	if got.Number.Cmp(big.NewInt(103)) != 0 {
		t.Fatalf("drained header = %s, want 103", got.Number)
	}
	if len(headers) != 0 {
		t.Fatalf("channel still has %d headers", len(headers))
	}

	empty := make(chan *types.Header, 1)
	if got := drainLatestHeader(empty, first); got.Number.Cmp(big.NewInt(100)) != 0 {
		t.Fatalf("empty drain header = %s, want 100", got.Number)
	}
}

func TestQuoteUSDTDoesNotCallRouter(t *testing.T) {
	caller := &fakeCaller{}
	value, err := quoteTokenValueUSDT(context.Background(), caller, testRouterABI(t), usdt, big.NewInt(123))
	if err != nil {
		t.Fatal(err)
	}
	if value.Cmp(big.NewInt(123)) != 0 || caller.calls != 0 {
		t.Fatalf("value=%s calls=%d", value, caller.calls)
	}
}

func TestQuoteUsesBestAvailablePancakeV2Path(t *testing.T) {
	routerABI := testRouterABI(t)
	caller := &fakeCaller{results: []callResult{
		{data: packedAmounts(t, routerABI, 100, 9)},
		{data: packedAmounts(t, routerABI, 100, 20, 15)},
	}}
	token := common.HexToAddress("0x0000000000000000000000000000000000000001")
	value, err := quoteTokenValueUSDT(context.Background(), caller, routerABI, token, big.NewInt(100))
	if err != nil {
		t.Fatal(err)
	}
	if value.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("value=%s, want 15", value)
	}
	if caller.calls != 2 {
		t.Fatalf("calls=%d, want 2", caller.calls)
	}
}

func TestQuoteFallsBackWhenDirectPairIsMissing(t *testing.T) {
	routerABI := testRouterABI(t)
	caller := &fakeCaller{results: []callResult{
		{err: errors.New("PancakeLibrary: PAIR_NOT_FOUND")},
		{data: packedAmounts(t, routerABI, 100, 20, 15)},
	}}
	token := common.HexToAddress("0x0000000000000000000000000000000000000001")
	value, err := quoteTokenValueUSDT(context.Background(), caller, routerABI, token, big.NewInt(100))
	if err != nil {
		t.Fatal(err)
	}
	if value.Cmp(big.NewInt(15)) != 0 {
		t.Fatalf("value=%s, want 15", value)
	}
}

func TestQuoteFailsWhenAllPathsFail(t *testing.T) {
	caller := &fakeCaller{results: []callResult{{err: errors.New("direct")}, {err: errors.New("via WBNB")}}}
	token := common.HexToAddress("0x0000000000000000000000000000000000000001")
	_, err := quoteTokenValueUSDT(context.Background(), caller, testRouterABI(t), token, big.NewInt(100))
	if err == nil {
		t.Fatal("all paths failed, want error")
	}
}

func TestParseAddressesDeduplicates(t *testing.T) {
	value := "0x0000000000000000000000000000000000000001, 0x0000000000000000000000000000000000000002\n0x0000000000000000000000000000000000000001"
	addresses, err := parseAddresses("SWEEP_ADDRESSES", value)
	if err != nil {
		t.Fatal(err)
	}
	if len(addresses) != 2 {
		t.Fatalf("addresses=%d, want 2 unique addresses", len(addresses))
	}

	if _, err := parseAddresses("SWEEP_ADDRESSES", "not-an-address"); err == nil {
		t.Fatal("invalid address should return an error")
	}
}

func TestLoadConfigFromEnv(t *testing.T) {
	t.Setenv("SWEEP_ENABLED", "")
	t.Setenv("SWEEP_ADDRESSES", "")
	t.Setenv("SWEEP_TOKENS", "")
	t.Setenv("SWEEP_PRIVATE_KEY", "")
	t.Setenv("SWEEP_RPC", "")
	t.Setenv("SWEEP_COLLECTOR", "")
	t.Setenv("SWEEP_DRY_RUN", "")

	if _, err := LoadConfigFromEnv(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("empty env error = %v, want ErrNotConfigured", err)
	}

	t.Setenv("SWEEP_ADDRESSES", "0x0000000000000000000000000000000000000001")
	if _, err := LoadConfigFromEnv(); err == nil {
		t.Fatal("missing private key should return an error")
	}

	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SWEEP_PRIVATE_KEY", "0x"+hex.EncodeToString(crypto.FromECDSA(key)))
	t.Setenv("SWEEP_TOKENS", "0x00000000000000000000000000000000000000aa")
	t.Setenv("SWEEP_DRY_RUN", "true")

	cfg, err := LoadConfigFromEnv()
	if err != nil {
		t.Fatalf("LoadConfigFromEnv: %v", err)
	}
	if len(cfg.Addresses) != 1 || len(cfg.Tokens) != 1 || !cfg.DryRun {
		t.Fatalf("cfg = %#v", cfg)
	}
	if cfg.RPCURL != defaultRPC {
		t.Fatalf("RPCURL = %q, want %q", cfg.RPCURL, defaultRPC)
	}
	if cfg.Collector != common.HexToAddress(defaultCollector) {
		t.Fatalf("Collector = %s, want %s", cfg.Collector.Hex(), defaultCollector)
	}

	t.Setenv("SWEEP_ENABLED", "false")
	if _, err := LoadConfigFromEnv(); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("disabled error = %v, want ErrNotConfigured", err)
	}
}

func TestParsePrivateKey(t *testing.T) {
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	encoded := "0x" + hex.EncodeToString(crypto.FromECDSA(key))
	parsed, err := parsePrivateKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(crypto.FromECDSA(parsed), crypto.FromECDSA(key)) {
		t.Fatal("parsed private key does not match")
	}

	if _, err := parsePrivateKey(""); err == nil {
		t.Fatal("empty private key should return an error")
	}
}
