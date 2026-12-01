// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/// @title LighterEvmAddresses
/// @notice Official Lighter EVM Devnet 1.3.0 (Chain ID 19529 / 0x4C49) precompile & predeploy addresses.
library LighterEvmAddresses {
    address internal constant READ_CORE = 0x6600000000000000000000000000000000000000;
    address internal constant EVM_INTEROP_MANAGER = 0x6600000000000000000000000000000000000001;
    address internal constant EVM_TO_CORE_ENTRYPOINT = 0x6600000000000000000000000000000000000009;
    address internal constant WETH9 = 0x660000000000000000000000000000000000000c;
    address internal constant DEVNET_WUSDC = 0x10846f5B52bf7962FaBAC54EbBf981A03acdBE1a;

    uint32 internal constant ASSET_USDC = 3;
    uint16 internal constant SEL_ACCOUNT_INFO = 0x0001;
    uint16 internal constant SEL_MARKET_INFO = 0x0005;
    uint16 internal constant SEL_POSITION = 0x0007;
}

/// @title IEvmInteropManager
/// @notice Official Lighter EVM predeploy at 0x6600...0001 for EVM <-> Core token transfers.
interface IEvmInteropManager {
    enum RouteType {
        Perps,
        Spot
    }

    function sendToCore(
        uint32 assetIndex,
        address to,
        bool isL1Account,
        uint256 amount,
        RouteType routeType
    ) external payable returns (uint64 reqId);
}

/// @title IEvmToCoreEntrypoint
/// @notice Official Lighter EVM predeploy at 0x6600...0009 for async EVM -> Core order placement.
interface IEvmToCoreEntrypoint {
    function createOrder(
        uint48 accountIndex,
        uint16 marketIndex,
        uint48 clientOrderIndex,
        uint8 orderType,
        uint8 timeInForce,
        uint64 orderExpiry,
        uint48 amount,
        uint32 price,
        bool isAsk,
        bool reduceOnly,
        uint32 triggerPrice
    ) external returns (uint64 reqId);
}

/// @title LighterCoreReader
/// @notice Synchronous reader for the official READ_CORE precompile (0x6600...0000).
library LighterCoreReader {
    struct AccountInfo {
        bool found;
        uint8 accountType;
        uint48 accountIndex;
        uint48 masterAccountIndex;
        address l1Address;
        address evmAddress;
        int128 collateralBaseAmount;
    }

    struct MarketInfo {
        bool found;
        uint8 marketType;
        uint32 baseAssetId;
        uint32 quoteAssetId;
        uint32 takerFee;
        uint32 makerFee;
        uint64 minBaseAmount;
        uint64 minQuoteAmount;
        uint32 liquidationFee;
        uint64 indexPrice;
        uint64 markPrice;
        uint32 quoteMultiplier;
        int64 fundingRatePrefixSum;
        uint64 lastFundingRoundTimestamp;
    }

    struct PositionInfo {
        bool found;
        int64 position;
        uint56 entryQuote;
        uint16 initialMarginFraction;
        uint64 totalOrderCount;
        uint64 totalPositionTiedOrderCount;
        uint8 marginMode;
        int128 allocatedMargin;
        int64 lastFundingRatePrefixSum;
    }

    function readAccountInfo(address accountAddress, bool isL1Account)
        internal
        view
        returns (AccountInfo memory info)
    {
        bytes memory input = abi.encodePacked(
            LighterEvmAddresses.SEL_ACCOUNT_INFO,
            accountAddress,
            isL1Account
        );
        (bool ok, bytes memory raw) = LighterEvmAddresses.READ_CORE.staticcall(input);
        if (!ok || raw.length == 0) return info;

        (bool found, bytes memory payload) = abi.decode(raw, (bool, bytes));
        if (!found) return info;

        info.found = true;
        (
            info.accountType,
            info.accountIndex,
            info.masterAccountIndex,
            info.l1Address,
            info.evmAddress,
            info.collateralBaseAmount
        ) = abi.decode(payload, (uint8, uint48, uint48, address, address, int128));
    }

    function readMarketInfo(uint16 marketId) internal view returns (MarketInfo memory info) {
        bytes memory input = abi.encodePacked(LighterEvmAddresses.SEL_MARKET_INFO, marketId);
        (bool ok, bytes memory raw) = LighterEvmAddresses.READ_CORE.staticcall(input);
        if (!ok || raw.length == 0) return info;

        (bool found, bytes memory payload) = abi.decode(raw, (bool, bytes));
        if (!found) return info;

        info.found = true;
        (
            info.marketType,
            info.baseAssetId,
            info.quoteAssetId,
            info.takerFee,
            info.makerFee,
            info.minBaseAmount,
            info.minQuoteAmount,
            info.liquidationFee,
            info.indexPrice,
            info.markPrice,
            info.quoteMultiplier,
            info.fundingRatePrefixSum,
            info.lastFundingRoundTimestamp
        ) = abi.decode(
            payload,
            (
                uint8,
                uint32,
                uint32,
                uint32,
                uint32,
                uint64,
                uint64,
                uint32,
                uint64,
                uint64,
                uint32,
                int64,
                uint64
            )
        );
    }

    function readPosition(address accountAddress, bool isL1Account, uint16 marketId)
        internal
        view
        returns (PositionInfo memory info)
    {
        bytes memory input = abi.encodePacked(
            LighterEvmAddresses.SEL_POSITION,
            accountAddress,
            isL1Account,
            marketId
        );
        (bool ok, bytes memory raw) = LighterEvmAddresses.READ_CORE.staticcall(input);
        if (!ok || raw.length == 0) return info;

        (bool found, bytes memory payload) = abi.decode(raw, (bool, bytes));
        if (!found) return info;

        info.found = true;
        (
            info.position,
            info.entryQuote,
            info.initialMarginFraction,
            info.totalOrderCount,
            info.totalPositionTiedOrderCount,
            info.marginMode,
            info.allocatedMargin,
            info.lastFundingRatePrefixSum
        ) = abi.decode(
            payload,
            (int64, uint56, uint16, uint64, uint64, uint8, int128, int64)
        );
    }
}
