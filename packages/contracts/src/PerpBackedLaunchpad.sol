// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {
    IEvmInteropManager,
    IEvmToCoreEntrypoint,
    LighterCoreReader,
    LighterEvmAddresses
} from "./interfaces/ILighterInterop.sol";
import {LighterLaunchToken} from "./LighterLaunchToken.sol";

interface IERC20Minimal {
    function approve(address spender, uint256 amount) external returns (bool);
    function transfer(address to, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
}

/// @title PerpBackedLaunchpad
/// @notice Lighter EVM bonding-curve launchpad natively wired to Lighter EVM Devnet 1.3.0:
///         - Synchronous Core reads via READ_CORE (0x6600...0000)
///         - Async collateral transfers via EvmInteropManager (0x6600...0001)
///         - Async perp orders via EvmToCoreEntrypoint (0x6600...0009)
contract PerpBackedLaunchpad {
    uint256 public constant BPS = 10_000;
    uint256 public constant DEFAULT_VIRTUAL_USDC = 12_000e6;
    uint256 public constant DEFAULT_VIRTUAL_TOKENS = 1_000_000_000e18;

    address public immutable usdc; // Devnet wUSDC: 0x10846f5B52bf7962FaBAC54EbBf981A03acdBE1a
    address public immutable protocolTreasury;
    IEvmInteropManager public immutable interopManager;
    IEvmToCoreEntrypoint public immutable coreEntrypoint;

    struct FeeConfig {
        uint16 totalFeeBps;
        uint16 backingBps;
        uint16 creatorBps;
        uint16 protocolBps;
    }

    struct PerpPool {
        address token;
        address creator;
        uint16 perpMarketId;
        bool isShort;
        uint8 leverage;
        bool antiLiquidation;
        uint8 profitRatchetPct;
        uint256 virtualUsdcReserve;
        uint256 virtualTokenReserve;
        uint256 realUsdcReserve;
        uint256 perpCollateralUsdc;
        int256 pendingAsyncDeltaUsdc;
        FeeConfig fee;
    }

    uint256 public poolCount;
    uint48 public nextClientOrderIndex = 1;
    mapping(uint256 => PerpPool) public pools;

    event PoolCreated(
        uint256 indexed poolId,
        address indexed token,
        address indexed creator,
        uint16 perpMarketId,
        bool isShort,
        uint8 leverage
    );
    event Traded(
        uint256 indexed poolId,
        address indexed trader,
        bool isBuy,
        uint256 usdcAmount,
        uint256 tokenAmount,
        int256 pendingAsyncDeltaUsdc
    );
    event CoreMarginDeposited(uint256 indexed poolId, uint256 usdcAmount, uint64 reqId);
    event CoreRebalanceQueued(
        uint256 indexed poolId,
        uint16 indexed perpMarketId,
        bool isAsk,
        uint48 baseAmount,
        uint64 reqId
    );

    error InvalidFeeSplit();
    error InvalidAmount();
    error SlippageExceeded();

    constructor(address _usdc, address _protocolTreasury) {
        usdc = _usdc;
        protocolTreasury = _protocolTreasury;
        interopManager = IEvmInteropManager(LighterEvmAddresses.EVM_INTEROP_MANAGER);
        coreEntrypoint = IEvmToCoreEntrypoint(LighterEvmAddresses.EVM_TO_CORE_ENTRYPOINT);
    }

    /// @notice Synchronously reads live Lighter Core mark price for a pool's backing perp market
    function readLivePerpMarkPrice(uint256 poolId) external view returns (bool found, uint64 markPrice, uint64 indexPrice) {
        PerpPool storage p = pools[poolId];
        LighterCoreReader.MarketInfo memory m = LighterCoreReader.readMarketInfo(p.perpMarketId);
        return (m.found, m.markPrice, m.indexPrice);
    }

    /// @notice Synchronously reads this contract's Core account index & collateral
    function readCoreAccount() external view returns (bool found, uint48 accountIndex, int128 collateral) {
        LighterCoreReader.AccountInfo memory acc = LighterCoreReader.readAccountInfo(address(this), false);
        return (acc.found, acc.accountIndex, acc.collateralBaseAmount);
    }

    /// @notice Synchronously reads this contract's active Core perp position for a pool
    function readCorePosition(uint256 poolId)
        external
        view
        returns (bool found, int64 position, uint56 entryQuote, int128 allocatedMargin)
    {
        PerpPool storage p = pools[poolId];
        LighterCoreReader.PositionInfo memory pos = LighterCoreReader.readPosition(
            address(this),
            false,
            p.perpMarketId
        );
        return (pos.found, pos.position, pos.entryQuote, pos.allocatedMargin);
    }

    function createPool(
        string calldata name,
        string calldata symbol,
        uint16 perpMarketId,
        bool isShort,
        uint8 leverage,
        bool antiLiquidation,
        uint8 profitRatchetPct,
        FeeConfig calldata fee
    ) external returns (uint256 poolId, address tokenAddr) {
        if (fee.totalFeeBps > 500) revert InvalidFeeSplit();
        if (uint256(fee.backingBps) + uint256(fee.creatorBps) + uint256(fee.protocolBps) != fee.totalFeeBps) {
            revert InvalidFeeSplit();
        }
        require(leverage >= 1 && leverage <= 25, "Leverage out of range");

        LighterLaunchToken token = new LighterLaunchToken(name, symbol, address(this));
        tokenAddr = address(token);
        poolId = ++poolCount;

        pools[poolId] = PerpPool({
            token: tokenAddr,
            creator: msg.sender,
            perpMarketId: perpMarketId,
            isShort: isShort,
            leverage: leverage,
            antiLiquidation: antiLiquidation,
            profitRatchetPct: profitRatchetPct,
            virtualUsdcReserve: DEFAULT_VIRTUAL_USDC,
            virtualTokenReserve: DEFAULT_VIRTUAL_TOKENS,
            realUsdcReserve: 0,
            perpCollateralUsdc: 0,
            pendingAsyncDeltaUsdc: 0,
            fee: fee
        });

        emit PoolCreated(poolId, tokenAddr, msg.sender, perpMarketId, isShort, leverage);
    }

    function buy(uint256 poolId, uint256 usdcIn, uint256 minTokensOut) external returns (uint256 tokensOut) {
        if (usdcIn == 0) revert InvalidAmount();
        PerpPool storage p = pools[poolId];
        require(p.token != address(0), "Pool not found");

        IERC20Minimal(usdc).transferFrom(msg.sender, address(this), usdcIn);

        uint256 feeTotal = (usdcIn * p.fee.totalFeeBps) / BPS;
        uint256 feeBacking = (usdcIn * p.fee.backingBps) / BPS;
        uint256 feeCreator = (usdcIn * p.fee.creatorBps) / BPS;
        uint256 feeProtocol = feeTotal - feeBacking - feeCreator;
        uint256 netUsdc = usdcIn - feeTotal;

        if (feeCreator > 0) IERC20Minimal(usdc).transfer(p.creator, feeCreator);
        if (feeProtocol > 0) IERC20Minimal(usdc).transfer(protocolTreasury, feeProtocol);

        uint256 k = p.virtualUsdcReserve * p.virtualTokenReserve;
        uint256 newVUsdc = p.virtualUsdcReserve + netUsdc;
        uint256 newVTokens = k / newVUsdc;
        tokensOut = p.virtualTokenReserve - newVTokens;
        if (tokensOut < minTokensOut) revert SlippageExceeded();

        p.virtualUsdcReserve = newVUsdc;
        p.virtualTokenReserve = newVTokens;
        p.realUsdcReserve += netUsdc;

        uint256 marginAdd = (netUsdc / 2) + feeBacking;
        p.perpCollateralUsdc += marginAdd;
        p.pendingAsyncDeltaUsdc += int256(marginAdd * p.leverage);

        LighterLaunchToken(p.token).mint(msg.sender, tokensOut);

        emit Traded(poolId, msg.sender, true, usdcIn, tokensOut, p.pendingAsyncDeltaUsdc);
    }

    function sell(uint256 poolId, uint256 tokensIn, uint256 minUsdcOut) external returns (uint256 netUsdcOut) {
        if (tokensIn == 0) revert InvalidAmount();
        PerpPool storage p = pools[poolId];
        require(p.token != address(0), "Pool not found");

        LighterLaunchToken(p.token).burn(msg.sender, tokensIn);

        uint256 k = p.virtualUsdcReserve * p.virtualTokenReserve;
        uint256 newVTokens = p.virtualTokenReserve + tokensIn;
        uint256 newVUsdc = k / newVTokens;
        uint256 grossUsdc = p.virtualUsdcReserve - newVUsdc;
        if (grossUsdc > p.realUsdcReserve) grossUsdc = p.realUsdcReserve;

        uint256 feeTotal = (grossUsdc * p.fee.totalFeeBps) / BPS;
        uint256 feeBacking = (grossUsdc * p.fee.backingBps) / BPS;
        uint256 feeCreator = (grossUsdc * p.fee.creatorBps) / BPS;
        uint256 feeProtocol = feeTotal - feeBacking - feeCreator;
        netUsdcOut = grossUsdc - feeTotal;
        if (netUsdcOut < minUsdcOut) revert SlippageExceeded();

        p.virtualUsdcReserve = newVUsdc;
        p.virtualTokenReserve = newVTokens;
        p.realUsdcReserve -= grossUsdc;

        uint256 marginReduce = (grossUsdc * 45) / 100;
        p.perpCollateralUsdc = p.perpCollateralUsdc > marginReduce
            ? p.perpCollateralUsdc - marginReduce + feeBacking
            : feeBacking;
        p.pendingAsyncDeltaUsdc -= int256(marginReduce * p.leverage);

        if (feeCreator > 0) IERC20Minimal(usdc).transfer(p.creator, feeCreator);
        if (feeProtocol > 0) IERC20Minimal(usdc).transfer(protocolTreasury, feeProtocol);
        IERC20Minimal(usdc).transfer(msg.sender, netUsdcOut);

        emit Traded(poolId, msg.sender, false, grossUsdc, tokensIn, p.pendingAsyncDeltaUsdc);
    }

    /// @notice Transfers USDC collateral from this contract to its EVM-controlled Lighter Core master account.
    ///         First call automatically allocates the contract's Core account (+146k gas).
    function depositMarginToCore(uint256 poolId, uint256 usdcAmount) external returns (uint64 reqId) {
        require(usdcAmount > 0 && pools[poolId].token != address(0), "Invalid deposit");
        IERC20Minimal(usdc).approve(address(interopManager), usdcAmount);
        reqId = interopManager.sendToCore(
            LighterEvmAddresses.ASSET_USDC,
            address(this),
            false,
            usdcAmount,
            IEvmInteropManager.RouteType.Perps
        );
        emit CoreMarginDeposited(poolId, usdcAmount, reqId);
    }

    /// @notice Flushes batched pending perp delta to Lighter Core via EvmToCoreEntrypoint.createOrder
    function flushCoreRebalance(uint256 poolId, uint48 baseAmount, uint32 limitPrice)
        external
        returns (uint64 reqId)
    {
        PerpPool storage p = pools[poolId];
        int256 delta = p.pendingAsyncDeltaUsdc;
        require(delta != 0 && baseAmount > 0, "Nothing to rebalance");

        LighterCoreReader.AccountInfo memory acc = LighterCoreReader.readAccountInfo(address(this), false);
        require(acc.found, "Core account not initialized; call depositMarginToCore first");

        bool increasing = delta > 0;
        bool isAsk = increasing ? p.isShort : !p.isShort;
        uint48 clientOrderId = nextClientOrderIndex++;

        p.pendingAsyncDeltaUsdc = 0;

        // orderType = 1 (market), timeInForce = 0 (IOC), orderExpiry = 0 (market)
        reqId = coreEntrypoint.createOrder(
            acc.accountIndex,
            p.perpMarketId,
            clientOrderId,
            1,
            0,
            0,
            baseAmount,
            limitPrice,
            isAsk,
            !increasing,
            0
        );

        emit CoreRebalanceQueued(poolId, p.perpMarketId, isAsk, baseAmount, reqId);
    }
}
