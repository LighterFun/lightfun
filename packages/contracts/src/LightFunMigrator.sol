// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {LightFunMigratedToken} from "./LightFunMigratedToken.sol";

interface IUniV2Factory {
    function getPair(address tokenA, address tokenB) external view returns (address pair);
    function createPair(address tokenA, address tokenB) external returns (address pair);
}

interface IUniV2Pair {
    function mint(address to) external returns (uint256 liquidity);
}

interface IWETH9 {
    function deposit() external payable;
    function transfer(address to, uint256 amount) external returns (bool);
}

interface IERC20Quote {
    function transfer(address to, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
}

/// @title LightFunMigrator
/// @notice Atomic L2 -> Lighter EVM token migrator (same bytecode for Devnet and Mainnet).
///         1) Deploys an immutable ERC-20 token matching the L2 launch metadata.
///         2) Distributes exact 1:1 holder balances to all L2 holder addresses (single-tx or multi-batch).
///         3) Wraps ETH -> WETH (or pulls ERC-20 quote like USDC on Mainnet), creates/seeds the UniV2 pool,
///            permanently burns LP tokens to 0x...dEaD, and closes minting forever.
contract LightFunMigrator {
    address public constant DEAD = 0x000000000000000000000000000000000000dEaD;

    address public owner;
    address public immutable factory;
    address public immutable weth;

    struct MigrationRecord {
        address token;
        address pair;
        address quoteToken;
        uint256 poolTokenAmount;
        uint256 quoteAmount;
        uint256 holdersCount;
        bool finalized;
    }

    mapping(bytes32 => MigrationRecord) public migrations;

    event OwnershipTransferred(address indexed previousOwner, address indexed newOwner);
    event MigrationStarted(bytes32 indexed launchKey, string launchId, address indexed token);
    event HoldersDistributed(bytes32 indexed launchKey, address indexed token, uint256 count, uint256 totalMinted);
    event TokenMigrated(
        bytes32 indexed launchKey,
        string launchId,
        address indexed token,
        address indexed pair,
        address quoteToken,
        uint256 poolTokenAmount,
        uint256 quoteAmount,
        uint256 holdersCount,
        uint256 burnedLp
    );

    error OnlyOwner();
    error ZeroAddress();
    error AlreadyMigrated();
    error MigrationNotStarted();
    error AlreadyFinalized();
    error LengthMismatch();
    error InvalidLiquidity();

    modifier onlyOwner() {
        if (msg.sender != owner) revert OnlyOwner();
        _;
    }

    constructor(address _factory, address _weth) {
        if (_factory == address(0) || _weth == address(0)) revert ZeroAddress();
        owner = msg.sender;
        factory = _factory;
        weth = _weth;
    }

    function transferOwnership(address newOwner) external onlyOwner {
        if (newOwner == address(0)) revert ZeroAddress();
        emit OwnershipTransferred(owner, newOwner);
        owner = newOwner;
    }

    /// @notice Single-transaction migration backed by native ETH (auto-wrapped to WETH for UniV2 pair).
    function migrateWithETH(
        string calldata launchId,
        string calldata name,
        string calldata symbol,
        address[] calldata holders,
        uint256[] calldata amounts,
        uint256 poolTokenAmount
    ) external payable onlyOwner returns (address tokenAddr, address pairAddr) {
        if (holders.length != amounts.length) revert LengthMismatch();
        if (poolTokenAmount == 0 || msg.value == 0) revert InvalidLiquidity();

        bytes32 key = keccak256(bytes(launchId));
        if (migrations[key].token != address(0)) revert AlreadyMigrated();

        LightFunMigratedToken token = new LightFunMigratedToken(name, symbol, address(this));
        tokenAddr = address(token);

        migrations[key].token = tokenAddr;
        emit MigrationStarted(key, launchId, tokenAddr);

        uint256 distributed = _mintHolders(token, holders, amounts);
        migrations[key].holdersCount = holders.length;
        if (holders.length > 0) {
            emit HoldersDistributed(key, tokenAddr, holders.length, distributed);
        }

        IWETH9(weth).deposit{value: msg.value}();
        pairAddr = _seedPoolAndFinalize(key, launchId, token, weth, poolTokenAmount, msg.value);
    }

    /// @notice Single-transaction migration backed by an ERC-20 quote token (e.g. USDC on Lighter EVM Mainnet).
    function migrateWithERC20(
        string calldata launchId,
        string calldata name,
        string calldata symbol,
        address quoteToken,
        address[] calldata holders,
        uint256[] calldata amounts,
        uint256 poolTokenAmount,
        uint256 quoteAmount
    ) external onlyOwner returns (address tokenAddr, address pairAddr) {
        if (quoteToken == address(0)) revert ZeroAddress();
        if (holders.length != amounts.length) revert LengthMismatch();
        if (poolTokenAmount == 0 || quoteAmount == 0) revert InvalidLiquidity();

        bytes32 key = keccak256(bytes(launchId));
        if (migrations[key].token != address(0)) revert AlreadyMigrated();

        LightFunMigratedToken token = new LightFunMigratedToken(name, symbol, address(this));
        tokenAddr = address(token);

        migrations[key].token = tokenAddr;
        emit MigrationStarted(key, launchId, tokenAddr);

        uint256 distributed = _mintHolders(token, holders, amounts);
        migrations[key].holdersCount = holders.length;
        if (holders.length > 0) {
            emit HoldersDistributed(key, tokenAddr, holders.length, distributed);
        }

        require(IERC20Quote(quoteToken).transferFrom(msg.sender, address(this), quoteAmount), "QUOTE_PULL_FAILED");
        pairAddr = _seedPoolAndFinalize(key, launchId, token, quoteToken, poolTokenAmount, quoteAmount);
    }

    /// @notice Multi-transaction flow step 1 (for large launches with hundreds/thousands of L2 holders).
    function beginMigration(
        string calldata launchId,
        string calldata name,
        string calldata symbol
    ) external onlyOwner returns (address tokenAddr) {
        bytes32 key = keccak256(bytes(launchId));
        if (migrations[key].token != address(0)) revert AlreadyMigrated();

        LightFunMigratedToken token = new LightFunMigratedToken(name, symbol, address(this));
        tokenAddr = address(token);
        migrations[key].token = tokenAddr;
        emit MigrationStarted(key, launchId, tokenAddr);
    }

    /// @notice Multi-transaction flow step 2: distribute one chunk of L2 holders 1:1.
    function distributeBatch(
        string calldata launchId,
        address[] calldata holders,
        uint256[] calldata amounts
    ) external onlyOwner {
        if (holders.length != amounts.length) revert LengthMismatch();
        bytes32 key = keccak256(bytes(launchId));
        MigrationRecord storage rec = migrations[key];
        if (rec.token == address(0)) revert MigrationNotStarted();
        if (rec.finalized) revert AlreadyFinalized();

        uint256 distributed = _mintHolders(LightFunMigratedToken(rec.token), holders, amounts);
        rec.holdersCount += holders.length;
        emit HoldersDistributed(key, rec.token, holders.length, distributed);
    }

    /// @notice Multi-transaction flow step 3 (ETH quote): wrap ETH, create pool, burn LP, close minting.
    function finalizeWithETH(
        string calldata launchId,
        uint256 poolTokenAmount
    ) external payable onlyOwner returns (address pairAddr) {
        if (poolTokenAmount == 0 || msg.value == 0) revert InvalidLiquidity();
        bytes32 key = keccak256(bytes(launchId));
        MigrationRecord storage rec = migrations[key];
        if (rec.token == address(0)) revert MigrationNotStarted();
        if (rec.finalized) revert AlreadyFinalized();

        IWETH9(weth).deposit{value: msg.value}();
        pairAddr = _seedPoolAndFinalize(
            key,
            launchId,
            LightFunMigratedToken(rec.token),
            weth,
            poolTokenAmount,
            msg.value
        );
    }

    /// @notice Multi-transaction flow step 3 (ERC-20 quote, e.g. USDC): pull quote, create pool, burn LP, close minting.
    function finalizeWithERC20(
        string calldata launchId,
        address quoteToken,
        uint256 poolTokenAmount,
        uint256 quoteAmount
    ) external onlyOwner returns (address pairAddr) {
        if (quoteToken == address(0)) revert ZeroAddress();
        if (poolTokenAmount == 0 || quoteAmount == 0) revert InvalidLiquidity();
        bytes32 key = keccak256(bytes(launchId));
        MigrationRecord storage rec = migrations[key];
        if (rec.token == address(0)) revert MigrationNotStarted();
        if (rec.finalized) revert AlreadyFinalized();

        require(IERC20Quote(quoteToken).transferFrom(msg.sender, address(this), quoteAmount), "QUOTE_PULL_FAILED");
        pairAddr = _seedPoolAndFinalize(
            key,
            launchId,
            LightFunMigratedToken(rec.token),
            quoteToken,
            poolTokenAmount,
            quoteAmount
        );
    }

    function _mintHolders(
        LightFunMigratedToken token,
        address[] calldata holders,
        uint256[] calldata amounts
    ) internal returns (uint256 totalMinted) {
        uint256 len = holders.length;
        for (uint256 i = 0; i < len; ) {
            address h = holders[i];
            uint256 amt = amounts[i];
            if (h != address(0) && amt > 0) {
                token.mint(h, amt);
                totalMinted += amt;
            }
            unchecked {
                ++i;
            }
        }
    }

    function _seedPoolAndFinalize(
        bytes32 key,
        string calldata launchId,
        LightFunMigratedToken token,
        address quoteToken,
        uint256 poolTokenAmount,
        uint256 quoteAmount
    ) internal returns (address pairAddr) {
        pairAddr = IUniV2Factory(factory).getPair(address(token), quoteToken);
        if (pairAddr == address(0)) {
            pairAddr = IUniV2Factory(factory).createPair(address(token), quoteToken);
        }

        token.mint(pairAddr, poolTokenAmount);
        require(IERC20Quote(quoteToken).transfer(pairAddr, quoteAmount), "QUOTE_SEED_FAILED");

        uint256 burnedLp = IUniV2Pair(pairAddr).mint(DEAD);
        token.finishMinting();

        MigrationRecord storage rec = migrations[key];
        rec.pair = pairAddr;
        rec.quoteToken = quoteToken;
        rec.poolTokenAmount = poolTokenAmount;
        rec.quoteAmount = quoteAmount;
        rec.finalized = true;

        emit TokenMigrated(
            key,
            launchId,
            address(token),
            pairAddr,
            quoteToken,
            poolTokenAmount,
            quoteAmount,
            rec.holdersCount,
            burnedLp
        );
    }
}
