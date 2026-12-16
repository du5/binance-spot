// Code generated - DO NOT EDIT.
// This file is a generated binding and any manual changes will be lost.

package sweep

import (
	"errors"
	"math/big"
	"strings"

	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/accounts/abi/bind"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/event"
)

// Reference imports to suppress errors if they are not otherwise used.
var (
	_ = errors.New
	_ = big.NewInt
	_ = strings.NewReader
	_ = ethereum.NotFound
	_ = bind.Bind
	_ = common.Big1
	_ = types.BloomLookup
	_ = event.NewSubscription
	_ = abi.ConvertType
)

// MainMetaData contains all meta data concerning the Main contract.
var MainMetaData = &bind.MetaData{
	ABI: "[{\"inputs\":[{\"internalType\":\"address\",\"name\":\"relayer_\",\"type\":\"address\"}],\"stateMutability\":\"nonpayable\",\"type\":\"constructor\"},{\"inputs\":[],\"name\":\"BNBTransferFailed\",\"type\":\"error\"},{\"inputs\":[],\"name\":\"InvalidTokenOrAddress\",\"type\":\"error\"},{\"inputs\":[],\"name\":\"ReentrancyGuardReentrantCall\",\"type\":\"error\"},{\"inputs\":[{\"internalType\":\"address\",\"name\":\"token\",\"type\":\"address\"}],\"name\":\"SafeERC20FailedOperation\",\"type\":\"error\"},{\"inputs\":[],\"name\":\"Unauthorized\",\"type\":\"error\"},{\"anonymous\":false,\"inputs\":[{\"indexed\":true,\"internalType\":\"address\",\"name\":\"collector\",\"type\":\"address\"},{\"indexed\":false,\"internalType\":\"uint256\",\"name\":\"amount\",\"type\":\"uint256\"}],\"name\":\"BNBSwept\",\"type\":\"event\"},{\"anonymous\":false,\"inputs\":[{\"indexed\":true,\"internalType\":\"address\",\"name\":\"token\",\"type\":\"address\"},{\"indexed\":true,\"internalType\":\"address\",\"name\":\"collector\",\"type\":\"address\"},{\"indexed\":false,\"internalType\":\"uint256\",\"name\":\"amount\",\"type\":\"uint256\"}],\"name\":\"TokenSwept\",\"type\":\"event\"},{\"inputs\":[],\"name\":\"RELAYER\",\"outputs\":[{\"internalType\":\"address\",\"name\":\"\",\"type\":\"address\"}],\"stateMutability\":\"view\",\"type\":\"function\"},{\"inputs\":[{\"internalType\":\"address\",\"name\":\"collector\",\"type\":\"address\"}],\"name\":\"sweepBNB\",\"outputs\":[],\"stateMutability\":\"nonpayable\",\"type\":\"function\"},{\"inputs\":[{\"internalType\":\"address\",\"name\":\"token\",\"type\":\"address\"},{\"internalType\":\"address\",\"name\":\"collector\",\"type\":\"address\"}],\"name\":\"sweepToken\",\"outputs\":[],\"stateMutability\":\"nonpayable\",\"type\":\"function\"},{\"inputs\":[{\"internalType\":\"address[]\",\"name\":\"tokens\",\"type\":\"address[]\"},{\"internalType\":\"address\",\"name\":\"collector\",\"type\":\"address\"}],\"name\":\"sweepTokens\",\"outputs\":[],\"stateMutability\":\"nonpayable\",\"type\":\"function\"},{\"stateMutability\":\"payable\",\"type\":\"receive\"}]",
}

// MainABI is the input ABI used to generate the binding from.
// Deprecated: Use MainMetaData.ABI instead.
var MainABI = MainMetaData.ABI

// Main is an auto generated Go binding around an Ethereum contract.
type Main struct {
	MainCaller     // Read-only binding to the contract
	MainTransactor // Write-only binding to the contract
	MainFilterer   // Log filterer for contract events
}

// MainCaller is an auto generated read-only Go binding around an Ethereum contract.
type MainCaller struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// MainTransactor is an auto generated write-only Go binding around an Ethereum contract.
type MainTransactor struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// MainFilterer is an auto generated log filtering Go binding around an Ethereum contract events.
type MainFilterer struct {
	contract *bind.BoundContract // Generic contract wrapper for the low level calls
}

// MainSession is an auto generated Go binding around an Ethereum contract,
// with pre-set call and transact options.
type MainSession struct {
	Contract     *Main             // Generic contract binding to set the session for
	CallOpts     bind.CallOpts     // Call options to use throughout this session
	TransactOpts bind.TransactOpts // Transaction auth options to use throughout this session
}

// MainCallerSession is an auto generated read-only Go binding around an Ethereum contract,
// with pre-set call options.
type MainCallerSession struct {
	Contract *MainCaller   // Generic contract caller binding to set the session for
	CallOpts bind.CallOpts // Call options to use throughout this session
}

// MainTransactorSession is an auto generated write-only Go binding around an Ethereum contract,
// with pre-set transact options.
type MainTransactorSession struct {
	Contract     *MainTransactor   // Generic contract transactor binding to set the session for
	TransactOpts bind.TransactOpts // Transaction auth options to use throughout this session
}

// MainRaw is an auto generated low-level Go binding around an Ethereum contract.
type MainRaw struct {
	Contract *Main // Generic contract binding to access the raw methods on
}

// MainCallerRaw is an auto generated low-level read-only Go binding around an Ethereum contract.
type MainCallerRaw struct {
	Contract *MainCaller // Generic read-only contract binding to access the raw methods on
}

// MainTransactorRaw is an auto generated low-level write-only Go binding around an Ethereum contract.
type MainTransactorRaw struct {
	Contract *MainTransactor // Generic write-only contract binding to access the raw methods on
}

// NewMain creates a new instance of Main, bound to a specific deployed contract.
func NewMain(address common.Address, backend bind.ContractBackend) (*Main, error) {
	contract, err := bindMain(address, backend, backend, backend)
	if err != nil {
		return nil, err
	}
	return &Main{MainCaller: MainCaller{contract: contract}, MainTransactor: MainTransactor{contract: contract}, MainFilterer: MainFilterer{contract: contract}}, nil
}

// NewMainCaller creates a new read-only instance of Main, bound to a specific deployed contract.
func NewMainCaller(address common.Address, caller bind.ContractCaller) (*MainCaller, error) {
	contract, err := bindMain(address, caller, nil, nil)
	if err != nil {
		return nil, err
	}
	return &MainCaller{contract: contract}, nil
}

// NewMainTransactor creates a new write-only instance of Main, bound to a specific deployed contract.
func NewMainTransactor(address common.Address, transactor bind.ContractTransactor) (*MainTransactor, error) {
	contract, err := bindMain(address, nil, transactor, nil)
	if err != nil {
		return nil, err
	}
	return &MainTransactor{contract: contract}, nil
}

// NewMainFilterer creates a new log filterer instance of Main, bound to a specific deployed contract.
func NewMainFilterer(address common.Address, filterer bind.ContractFilterer) (*MainFilterer, error) {
	contract, err := bindMain(address, nil, nil, filterer)
	if err != nil {
		return nil, err
	}
	return &MainFilterer{contract: contract}, nil
}

// bindMain binds a generic wrapper to an already deployed contract.
func bindMain(address common.Address, caller bind.ContractCaller, transactor bind.ContractTransactor, filterer bind.ContractFilterer) (*bind.BoundContract, error) {
	parsed, err := MainMetaData.GetAbi()
	if err != nil {
		return nil, err
	}
	return bind.NewBoundContract(address, *parsed, caller, transactor, filterer), nil
}

// Call invokes the (constant) contract method with params as input values and
// sets the output to result. The result type might be a single field for simple
// returns, a slice of interfaces for anonymous returns and a struct for named
// returns.
func (_Main *MainRaw) Call(opts *bind.CallOpts, result *[]interface{}, method string, params ...interface{}) error {
	return _Main.Contract.MainCaller.contract.Call(opts, result, method, params...)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (_Main *MainRaw) Transfer(opts *bind.TransactOpts) (*types.Transaction, error) {
	return _Main.Contract.MainTransactor.contract.Transfer(opts)
}

// Transact invokes the (paid) contract method with params as input values.
func (_Main *MainRaw) Transact(opts *bind.TransactOpts, method string, params ...interface{}) (*types.Transaction, error) {
	return _Main.Contract.MainTransactor.contract.Transact(opts, method, params...)
}

// Call invokes the (constant) contract method with params as input values and
// sets the output to result. The result type might be a single field for simple
// returns, a slice of interfaces for anonymous returns and a struct for named
// returns.
func (_Main *MainCallerRaw) Call(opts *bind.CallOpts, result *[]interface{}, method string, params ...interface{}) error {
	return _Main.Contract.contract.Call(opts, result, method, params...)
}

// Transfer initiates a plain transaction to move funds to the contract, calling
// its default method if one is available.
func (_Main *MainTransactorRaw) Transfer(opts *bind.TransactOpts) (*types.Transaction, error) {
	return _Main.Contract.contract.Transfer(opts)
}

// Transact invokes the (paid) contract method with params as input values.
func (_Main *MainTransactorRaw) Transact(opts *bind.TransactOpts, method string, params ...interface{}) (*types.Transaction, error) {
	return _Main.Contract.contract.Transact(opts, method, params...)
}

// RELAYER is a free data retrieval call binding the contract method 0x2483e715.
//
// Solidity: function RELAYER() view returns(address)
func (_Main *MainCaller) RELAYER(opts *bind.CallOpts) (common.Address, error) {
	var out []interface{}
	err := _Main.contract.Call(opts, &out, "RELAYER")

	if err != nil {
		return *new(common.Address), err
	}

	out0 := *abi.ConvertType(out[0], new(common.Address)).(*common.Address)

	return out0, err

}

// RELAYER is a free data retrieval call binding the contract method 0x2483e715.
//
// Solidity: function RELAYER() view returns(address)
func (_Main *MainSession) RELAYER() (common.Address, error) {
	return _Main.Contract.RELAYER(&_Main.CallOpts)
}

// RELAYER is a free data retrieval call binding the contract method 0x2483e715.
//
// Solidity: function RELAYER() view returns(address)
func (_Main *MainCallerSession) RELAYER() (common.Address, error) {
	return _Main.Contract.RELAYER(&_Main.CallOpts)
}

// SweepBNB is a paid mutator transaction binding the contract method 0x3a43c687.
//
// Solidity: function sweepBNB(address collector) returns()
func (_Main *MainTransactor) SweepBNB(opts *bind.TransactOpts, collector common.Address) (*types.Transaction, error) {
	return _Main.contract.Transact(opts, "sweepBNB", collector)
}

// SweepBNB is a paid mutator transaction binding the contract method 0x3a43c687.
//
// Solidity: function sweepBNB(address collector) returns()
func (_Main *MainSession) SweepBNB(collector common.Address) (*types.Transaction, error) {
	return _Main.Contract.SweepBNB(&_Main.TransactOpts, collector)
}

// SweepBNB is a paid mutator transaction binding the contract method 0x3a43c687.
//
// Solidity: function sweepBNB(address collector) returns()
func (_Main *MainTransactorSession) SweepBNB(collector common.Address) (*types.Transaction, error) {
	return _Main.Contract.SweepBNB(&_Main.TransactOpts, collector)
}

// SweepToken is a paid mutator transaction binding the contract method 0x258836fe.
//
// Solidity: function sweepToken(address token, address collector) returns()
func (_Main *MainTransactor) SweepToken(opts *bind.TransactOpts, token common.Address, collector common.Address) (*types.Transaction, error) {
	return _Main.contract.Transact(opts, "sweepToken", token, collector)
}

// SweepToken is a paid mutator transaction binding the contract method 0x258836fe.
//
// Solidity: function sweepToken(address token, address collector) returns()
func (_Main *MainSession) SweepToken(token common.Address, collector common.Address) (*types.Transaction, error) {
	return _Main.Contract.SweepToken(&_Main.TransactOpts, token, collector)
}

// SweepToken is a paid mutator transaction binding the contract method 0x258836fe.
//
// Solidity: function sweepToken(address token, address collector) returns()
func (_Main *MainTransactorSession) SweepToken(token common.Address, collector common.Address) (*types.Transaction, error) {
	return _Main.Contract.SweepToken(&_Main.TransactOpts, token, collector)
}

// SweepTokens is a paid mutator transaction binding the contract method 0x7071f0c4.
//
// Solidity: function sweepTokens(address[] tokens, address collector) returns()
func (_Main *MainTransactor) SweepTokens(opts *bind.TransactOpts, tokens []common.Address, collector common.Address) (*types.Transaction, error) {
	return _Main.contract.Transact(opts, "sweepTokens", tokens, collector)
}

// SweepTokens is a paid mutator transaction binding the contract method 0x7071f0c4.
//
// Solidity: function sweepTokens(address[] tokens, address collector) returns()
func (_Main *MainSession) SweepTokens(tokens []common.Address, collector common.Address) (*types.Transaction, error) {
	return _Main.Contract.SweepTokens(&_Main.TransactOpts, tokens, collector)
}

// SweepTokens is a paid mutator transaction binding the contract method 0x7071f0c4.
//
// Solidity: function sweepTokens(address[] tokens, address collector) returns()
func (_Main *MainTransactorSession) SweepTokens(tokens []common.Address, collector common.Address) (*types.Transaction, error) {
	return _Main.Contract.SweepTokens(&_Main.TransactOpts, tokens, collector)
}

// Receive is a paid mutator transaction binding the contract receive function.
//
// Solidity: receive() payable returns()
func (_Main *MainTransactor) Receive(opts *bind.TransactOpts) (*types.Transaction, error) {
	return _Main.contract.RawTransact(opts, nil) // calldata is disallowed for receive function
}

// Receive is a paid mutator transaction binding the contract receive function.
//
// Solidity: receive() payable returns()
func (_Main *MainSession) Receive() (*types.Transaction, error) {
	return _Main.Contract.Receive(&_Main.TransactOpts)
}

// Receive is a paid mutator transaction binding the contract receive function.
//
// Solidity: receive() payable returns()
func (_Main *MainTransactorSession) Receive() (*types.Transaction, error) {
	return _Main.Contract.Receive(&_Main.TransactOpts)
}

// MainBNBSweptIterator is returned from FilterBNBSwept and is used to iterate over the raw logs and unpacked data for BNBSwept events raised by the Main contract.
type MainBNBSweptIterator struct {
	Event *MainBNBSwept // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *MainBNBSweptIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(MainBNBSwept)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(MainBNBSwept)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *MainBNBSweptIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *MainBNBSweptIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// MainBNBSwept represents a BNBSwept event raised by the Main contract.
type MainBNBSwept struct {
	Collector common.Address
	Amount    *big.Int
	Raw       types.Log // Blockchain specific contextual infos
}

// FilterBNBSwept is a free log retrieval operation binding the contract event 0xdbd1ea0ad8c379019b5744f70c9e46e13d61d8786de9583dd63d1732fa3b824f.
//
// Solidity: event BNBSwept(address indexed collector, uint256 amount)
func (_Main *MainFilterer) FilterBNBSwept(opts *bind.FilterOpts, collector []common.Address) (*MainBNBSweptIterator, error) {

	var collectorRule []interface{}
	for _, collectorItem := range collector {
		collectorRule = append(collectorRule, collectorItem)
	}

	logs, sub, err := _Main.contract.FilterLogs(opts, "BNBSwept", collectorRule)
	if err != nil {
		return nil, err
	}
	return &MainBNBSweptIterator{contract: _Main.contract, event: "BNBSwept", logs: logs, sub: sub}, nil
}

// WatchBNBSwept is a free log subscription operation binding the contract event 0xdbd1ea0ad8c379019b5744f70c9e46e13d61d8786de9583dd63d1732fa3b824f.
//
// Solidity: event BNBSwept(address indexed collector, uint256 amount)
func (_Main *MainFilterer) WatchBNBSwept(opts *bind.WatchOpts, sink chan<- *MainBNBSwept, collector []common.Address) (event.Subscription, error) {

	var collectorRule []interface{}
	for _, collectorItem := range collector {
		collectorRule = append(collectorRule, collectorItem)
	}

	logs, sub, err := _Main.contract.WatchLogs(opts, "BNBSwept", collectorRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(MainBNBSwept)
				if err := _Main.contract.UnpackLog(event, "BNBSwept", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseBNBSwept is a log parse operation binding the contract event 0xdbd1ea0ad8c379019b5744f70c9e46e13d61d8786de9583dd63d1732fa3b824f.
//
// Solidity: event BNBSwept(address indexed collector, uint256 amount)
func (_Main *MainFilterer) ParseBNBSwept(log types.Log) (*MainBNBSwept, error) {
	event := new(MainBNBSwept)
	if err := _Main.contract.UnpackLog(event, "BNBSwept", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}

// MainTokenSweptIterator is returned from FilterTokenSwept and is used to iterate over the raw logs and unpacked data for TokenSwept events raised by the Main contract.
type MainTokenSweptIterator struct {
	Event *MainTokenSwept // Event containing the contract specifics and raw log

	contract *bind.BoundContract // Generic contract to use for unpacking event data
	event    string              // Event name to use for unpacking event data

	logs chan types.Log        // Log channel receiving the found contract events
	sub  ethereum.Subscription // Subscription for errors, completion and termination
	done bool                  // Whether the subscription completed delivering logs
	fail error                 // Occurred error to stop iteration
}

// Next advances the iterator to the subsequent event, returning whether there
// are any more events found. In case of a retrieval or parsing error, false is
// returned and Error() can be queried for the exact failure.
func (it *MainTokenSweptIterator) Next() bool {
	// If the iterator failed, stop iterating
	if it.fail != nil {
		return false
	}
	// If the iterator completed, deliver directly whatever's available
	if it.done {
		select {
		case log := <-it.logs:
			it.Event = new(MainTokenSwept)
			if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
				it.fail = err
				return false
			}
			it.Event.Raw = log
			return true

		default:
			return false
		}
	}
	// Iterator still in progress, wait for either a data or an error event
	select {
	case log := <-it.logs:
		it.Event = new(MainTokenSwept)
		if err := it.contract.UnpackLog(it.Event, it.event, log); err != nil {
			it.fail = err
			return false
		}
		it.Event.Raw = log
		return true

	case err := <-it.sub.Err():
		it.done = true
		it.fail = err
		return it.Next()
	}
}

// Error returns any retrieval or parsing error occurred during filtering.
func (it *MainTokenSweptIterator) Error() error {
	return it.fail
}

// Close terminates the iteration process, releasing any pending underlying
// resources.
func (it *MainTokenSweptIterator) Close() error {
	it.sub.Unsubscribe()
	return nil
}

// MainTokenSwept represents a TokenSwept event raised by the Main contract.
type MainTokenSwept struct {
	Token     common.Address
	Collector common.Address
	Amount    *big.Int
	Raw       types.Log // Blockchain specific contextual infos
}

// FilterTokenSwept is a free log retrieval operation binding the contract event 0x115d7b5114b5954762cc233b141a7c777a8f79d93f50af7216d645c87fb4883e.
//
// Solidity: event TokenSwept(address indexed token, address indexed collector, uint256 amount)
func (_Main *MainFilterer) FilterTokenSwept(opts *bind.FilterOpts, token []common.Address, collector []common.Address) (*MainTokenSweptIterator, error) {

	var tokenRule []interface{}
	for _, tokenItem := range token {
		tokenRule = append(tokenRule, tokenItem)
	}
	var collectorRule []interface{}
	for _, collectorItem := range collector {
		collectorRule = append(collectorRule, collectorItem)
	}

	logs, sub, err := _Main.contract.FilterLogs(opts, "TokenSwept", tokenRule, collectorRule)
	if err != nil {
		return nil, err
	}
	return &MainTokenSweptIterator{contract: _Main.contract, event: "TokenSwept", logs: logs, sub: sub}, nil
}

// WatchTokenSwept is a free log subscription operation binding the contract event 0x115d7b5114b5954762cc233b141a7c777a8f79d93f50af7216d645c87fb4883e.
//
// Solidity: event TokenSwept(address indexed token, address indexed collector, uint256 amount)
func (_Main *MainFilterer) WatchTokenSwept(opts *bind.WatchOpts, sink chan<- *MainTokenSwept, token []common.Address, collector []common.Address) (event.Subscription, error) {

	var tokenRule []interface{}
	for _, tokenItem := range token {
		tokenRule = append(tokenRule, tokenItem)
	}
	var collectorRule []interface{}
	for _, collectorItem := range collector {
		collectorRule = append(collectorRule, collectorItem)
	}

	logs, sub, err := _Main.contract.WatchLogs(opts, "TokenSwept", tokenRule, collectorRule)
	if err != nil {
		return nil, err
	}
	return event.NewSubscription(func(quit <-chan struct{}) error {
		defer sub.Unsubscribe()
		for {
			select {
			case log := <-logs:
				// New log arrived, parse the event and forward to the user
				event := new(MainTokenSwept)
				if err := _Main.contract.UnpackLog(event, "TokenSwept", log); err != nil {
					return err
				}
				event.Raw = log

				select {
				case sink <- event:
				case err := <-sub.Err():
					return err
				case <-quit:
					return nil
				}
			case err := <-sub.Err():
				return err
			case <-quit:
				return nil
			}
		}
	}), nil
}

// ParseTokenSwept is a log parse operation binding the contract event 0x115d7b5114b5954762cc233b141a7c777a8f79d93f50af7216d645c87fb4883e.
//
// Solidity: event TokenSwept(address indexed token, address indexed collector, uint256 amount)
func (_Main *MainFilterer) ParseTokenSwept(log types.Log) (*MainTokenSwept, error) {
	event := new(MainTokenSwept)
	if err := _Main.contract.UnpackLog(event, "TokenSwept", log); err != nil {
		return nil, err
	}
	event.Raw = log
	return event, nil
}
