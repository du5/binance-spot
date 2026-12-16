// SPDX-License-Identifier: MIT
pragma solidity ^0.8.36;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {
    SafeERC20
} from "@openzeppelin/contracts/token/ERC20/utils/SafeERC20.sol";
import {
    ReentrancyGuard
} from "@openzeppelin/contracts/utils/ReentrancyGuard.sol";

contract EIP7702 is ReentrancyGuard {
    using SafeERC20 for IERC20;

    address public immutable RELAYER;

    error Unauthorized();
    error InvalidTokenOrAddress();
    error BNBTransferFailed();

    event BNBSwept(address indexed collector, uint256 amount);
    event TokenSwept(
        address indexed token,
        address indexed collector,
        uint256 amount
    );

    constructor(address relayer_) {
        if (relayer_ == address(0) || relayer_ == address(this)) {
            revert InvalidTokenOrAddress();
        }
        RELAYER = relayer_;
    }

    modifier onlyRelayer() {
        if (msg.sender != RELAYER) revert Unauthorized();
        _;
    }
    receive() external payable {}

    function sweepBNB(address collector) external onlyRelayer nonReentrant {
        if (collector == address(0)) revert InvalidTokenOrAddress();

        uint256 amount = address(this).balance;
        if (amount == 0) return;

        (bool success, ) = payable(collector).call{value: amount}("");
        if (!success) revert BNBTransferFailed();

        emit BNBSwept(collector, amount);
    }

    function _sweepToken(address token, address collector) internal {
        if (token == address(0) || collector == address(0))
            revert InvalidTokenOrAddress();

        uint256 amount = IERC20(token).balanceOf(address(this));
        if (amount > 0) {
            IERC20(token).safeTransfer(collector, amount);
            emit TokenSwept(token, collector, amount);
        }
    }

    function sweepToken(
        address token,
        address collector
    ) external onlyRelayer nonReentrant {
        _sweepToken(token, collector);
    }

    function sweepTokens(
        address[] calldata tokens,
        address collector
    ) external onlyRelayer nonReentrant {
        for (uint256 i = 0; i < tokens.length; i++) {
            _sweepToken(tokens[i], collector);
        }
    }
}

