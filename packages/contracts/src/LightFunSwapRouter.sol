// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

interface IRouterUniV2Pair {
    function token0() external view returns (address);
    function token1() external view returns (address);
    function getReserves() external view returns (uint112 reserve0, uint112 reserve1, uint32 blockTimestampLast);
    function swap(uint256 amount0Out, uint256 amount1Out, address to, bytes calldata data) external;
}

interface IRouterWETH {
    function deposit() external payable;
    function withdraw(uint256 wad) external;
    function transfer(address to, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
    function balanceOf(address owner) external view returns (uint256);
}

interface IRouterERC20 {
    function transfer(address to, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
    function balanceOf(address owner) external view returns (uint256);
}

/// @title LightFunSwapRouter
/// @notice Seamless native ETH + WETH Uniswap V2 router for Lighter EVM.
///         - Buy with pure native ETH (auto-wraps, 0 approve, 1 tx) OR auto-combines ETH + WETH in 1 tx.
///         - Sell any token directly to native ETH (auto-unwraps WETH -> ETH).
///         - Supports both 1-hop (WETH <-> TOKEN) and 2-hop (WETH <-> MID <-> TOKEN) paths.
contract LightFunSwapRouter {
    address public immutable weth;
    uint256 private _locked = 1;

    event Swapped(
        address indexed trader,
        address indexed tokenIn,
        address indexed tokenOut,
        uint256 amountIn,
        uint256 amountOut
    );

    error Expired();
    error Reentrant();
    error InvalidPath();
    error ZeroAmount();
    error ZeroAddress();
    error SlippageExceeded();
    error EthTransferFailed();
    error PairMismatch();

    modifier nonReentrant() {
        if (_locked != 1) revert Reentrant();
        _locked = 2;
        _;
        _locked = 1;
    }

    modifier ensure(uint256 deadline) {
        if (block.timestamp > deadline) revert Expired();
        _;
    }

    constructor(address _weth) {
        if (_weth == address(0)) revert ZeroAddress();
        weth = _weth;
    }

    receive() external payable {}

    /// @notice Pure UniV2 constant-product output calculation (0.30% fee).
    function getAmountOut(
        uint256 amountIn,
        uint256 reserveIn,
        uint256 reserveOut
    ) public pure returns (uint256 amountOut) {
        if (amountIn == 0 || reserveIn == 0 || reserveOut == 0) return 0;
        uint256 amountInWithFee = amountIn * 997;
        uint256 numerator = amountInWithFee * reserveOut;
        uint256 denominator = reserveIn * 1000 + amountInWithFee;
        amountOut = numerator / denominator;
    }

    /// @notice Read-only quote across 1 or 2 UniV2 pairs starting from `tokenIn`.
    function quoteExactIn(
        address[] calldata pairs,
        address tokenIn,
        uint256 amountIn
    ) external view returns (uint256 amountOut, address tokenOut) {
        uint256 hops = pairs.length;
        if (hops == 0 || hops > 3) revert InvalidPath();
        uint256 curAmount = amountIn;
        address curToken = tokenIn;
        for (uint256 i = 0; i < hops; ) {
            (uint256 nextOut, address nextToken) = _quoteHop(pairs[i], curToken, curAmount);
            curAmount = nextOut;
            curToken = nextToken;
            unchecked {
                ++i;
            }
        }
        return (curAmount, curToken);
    }

    /// @notice Buy a token using native ETH (`msg.value`), WETH (`wethFromWallet`), or BOTH seamlessly in one tx.
    function buyToken(
        address[] calldata pairs,
        address tokenOut,
        uint256 wethFromWallet,
        uint256 minTokenOut,
        address to,
        uint256 deadline
    ) external payable nonReentrant ensure(deadline) returns (uint256 amountOut) {
        uint256 hops = pairs.length;
        if (hops == 0 || hops > 3) revert InvalidPath();
        if (to == address(0)) revert ZeroAddress();

        uint256 totalWethIn = msg.value + wethFromWallet;
        if (totalWethIn == 0) revert ZeroAmount();

        if (msg.value > 0) {
            IRouterWETH(weth).deposit{value: msg.value}();
            require(IRouterWETH(weth).transfer(pairs[0], msg.value), "WETH_SEND_FAILED");
        }
        if (wethFromWallet > 0) {
            require(IRouterWETH(weth).transferFrom(msg.sender, pairs[0], wethFromWallet), "WETH_PULL_FAILED");
        }

        uint256 balBefore = IRouterERC20(tokenOut).balanceOf(to);
        address finalToken = _executeHops(pairs, weth, totalWethIn, to);
        if (finalToken != tokenOut) revert PairMismatch();

        amountOut = IRouterERC20(tokenOut).balanceOf(to) - balBefore;
        if (amountOut < minTokenOut) revert SlippageExceeded();

        emit Swapped(msg.sender, weth, tokenOut, totalWethIn, amountOut);
    }

    /// @notice Sell a token and receive pure native ETH directly (auto-unwraps WETH -> ETH).
    function sellTokenForETH(
        address[] calldata pairs,
        address tokenIn,
        uint256 amountIn,
        uint256 minEthOut,
        address to,
        uint256 deadline
    ) external nonReentrant ensure(deadline) returns (uint256 ethOut) {
        uint256 hops = pairs.length;
        if (hops == 0 || hops > 3) revert InvalidPath();
        if (to == address(0)) revert ZeroAddress();
        if (amountIn == 0) revert ZeroAmount();

        uint256 wethBefore = IRouterWETH(weth).balanceOf(address(this));
        require(IRouterERC20(tokenIn).transferFrom(msg.sender, pairs[0], amountIn), "TOKEN_PULL_FAILED");

        address finalToken = _executeHops(pairs, tokenIn, amountIn, address(this));
        if (finalToken != weth) revert PairMismatch();

        ethOut = IRouterWETH(weth).balanceOf(address(this)) - wethBefore;
        if (ethOut < minEthOut) revert SlippageExceeded();

        IRouterWETH(weth).withdraw(ethOut);
        (bool ok, ) = to.call{value: ethOut}("");
        if (!ok) revert EthTransferFailed();

        emit Swapped(msg.sender, tokenIn, weth, amountIn, ethOut);
    }

    function _quoteHop(
        address pair,
        address tokenIn,
        uint256 amountIn
    ) internal view returns (uint256 amountOut, address tokenOut) {
        address t0 = IRouterUniV2Pair(pair).token0();
        address t1 = IRouterUniV2Pair(pair).token1();
        (uint112 r0, uint112 r1, ) = IRouterUniV2Pair(pair).getReserves();
        if (tokenIn == t0) {
            return (getAmountOut(amountIn, uint256(r0), uint256(r1)), t1);
        }
        if (tokenIn == t1) {
            return (getAmountOut(amountIn, uint256(r1), uint256(r0)), t0);
        }
        revert PairMismatch();
    }

    function _executeHops(
        address[] calldata pairs,
        address startToken,
        uint256 startAmount,
        address finalRecipient
    ) internal returns (address curToken) {
        uint256 hops = pairs.length;
        curToken = startToken;
        uint256 curAmount = startAmount;

        for (uint256 i = 0; i < hops; ) {
            address pair = pairs[i];
            address t0 = IRouterUniV2Pair(pair).token0();
            address t1 = IRouterUniV2Pair(pair).token1();
            (uint112 r0, uint112 r1, ) = IRouterUniV2Pair(pair).getReserves();

            bool zeroForOne;
            uint256 reserveIn;
            uint256 reserveOut;
            address nextToken;
            if (curToken == t0) {
                zeroForOne = true;
                reserveIn = uint256(r0);
                reserveOut = uint256(r1);
                nextToken = t1;
            } else if (curToken == t1) {
                zeroForOne = false;
                reserveIn = uint256(r1);
                reserveOut = uint256(r0);
                nextToken = t0;
            } else {
                revert PairMismatch();
            }

            // Use actual received input balance to support fee-on-transfer safety too
            uint256 actualIn = IRouterERC20(curToken).balanceOf(pair) - reserveIn;
            uint256 outAmt = getAmountOut(actualIn > 0 ? actualIn : curAmount, reserveIn, reserveOut);
            address recipient = i + 1 < hops ? pairs[i + 1] : finalRecipient;

            if (zeroForOne) {
                IRouterUniV2Pair(pair).swap(0, outAmt, recipient, new bytes(0));
            } else {
                IRouterUniV2Pair(pair).swap(outAmt, 0, recipient, new bytes(0));
            }

            curToken = nextToken;
            curAmount = outAmt;
            unchecked {
                ++i;
            }
        }
    }
}
