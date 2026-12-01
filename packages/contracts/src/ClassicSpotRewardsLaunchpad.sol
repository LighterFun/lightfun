// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

import {LighterLaunchToken} from "./LighterLaunchToken.sol";

interface IERC20Basic {
    function transfer(address to, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
}

/// @title ClassicSpotRewardsLaunchpad
/// @notice Classic Lighter EVM bonding curve with O(1) Spot Holder Rewards distribution.
///         Creators choose any Lighter Spot asset (LIT, ETH, XAUT, rhSPY, USDC, etc.)
///         to stream pro-rata rewards to token holders from trading fees.
contract ClassicSpotRewardsLaunchpad {
    uint256 public constant BPS = 10_000;
    uint256 public constant ACC_PRECISION = 1e18;
    uint256 public constant DEFAULT_VIRTUAL_USDC = 12_000e6;
    uint256 public constant DEFAULT_VIRTUAL_TOKENS = 1_000_000_000e18;

    address public immutable usdc;
    address public immutable protocolTreasury;

    struct RewardsPool {
        address token;
        address creator;
        address rewardToken; // address(0) => no holder rewards; otherwise ERC-20 / USDC
        uint16 totalFeeBps;
        uint16 rewardsBps;
        uint16 creatorBps;
        uint16 protocolBps;
        uint256 virtualUsdcReserve;
        uint256 virtualTokenReserve;
        uint256 realUsdcReserve;
        uint256 accRewardPerShare;
        uint256 totalRewardsAccrued;
    }

    uint256 public poolCount;
    mapping(uint256 => RewardsPool) public pools;
    mapping(uint256 => mapping(address => uint256)) public rewardDebt;
    mapping(uint256 => mapping(address => uint256)) public pendingRewards;

    event PoolCreated(uint256 indexed poolId, address indexed token, address indexed creator, address rewardToken);
    event RewardsClaimed(uint256 indexed poolId, address indexed holder, address rewardToken, uint256 amount);

    constructor(address _usdc, address _protocolTreasury) {
        usdc = _usdc;
        protocolTreasury = _protocolTreasury;
    }

    function createPool(
        string calldata name,
        string calldata symbol,
        address rewardToken,
        uint16 totalFeeBps,
        uint16 rewardsBps,
        uint16 creatorBps,
        uint16 protocolBps
    ) external returns (uint256 poolId, address tokenAddr) {
        require(totalFeeBps <= 500, "Max 5% fee");
        require(uint256(rewardsBps) + uint256(creatorBps) + uint256(protocolBps) == totalFeeBps, "Bad split");

        LighterLaunchToken token = new LighterLaunchToken(name, symbol, address(this));
        tokenAddr = address(token);
        poolId = ++poolCount;

        pools[poolId] = RewardsPool({
            token: tokenAddr,
            creator: msg.sender,
            rewardToken: rewardToken,
            totalFeeBps: totalFeeBps,
            rewardsBps: rewardsBps,
            creatorBps: creatorBps,
            protocolBps: protocolBps,
            virtualUsdcReserve: DEFAULT_VIRTUAL_USDC,
            virtualTokenReserve: DEFAULT_VIRTUAL_TOKENS,
            realUsdcReserve: 0,
            accRewardPerShare: 0,
            totalRewardsAccrued: 0
        });

        emit PoolCreated(poolId, tokenAddr, msg.sender, rewardToken);
    }

    function buy(uint256 poolId, uint256 usdcIn, uint256 minTokensOut) external returns (uint256 tokensOut) {
        RewardsPool storage p = pools[poolId];
        require(p.token != address(0) && usdcIn > 0, "Invalid buy");

        _checkpoint(poolId, msg.sender);
        IERC20Basic(usdc).transferFrom(msg.sender, address(this), usdcIn);

        uint256 feeTotal = (usdcIn * p.totalFeeBps) / BPS;
        uint256 feeRewards = (usdcIn * p.rewardsBps) / BPS;
        uint256 feeCreator = (usdcIn * p.creatorBps) / BPS;
        uint256 feeProtocol = feeTotal - feeRewards - feeCreator;
        uint256 netUsdc = usdcIn - feeTotal;

        if (feeCreator > 0) IERC20Basic(usdc).transfer(p.creator, feeCreator);
        if (feeProtocol > 0) IERC20Basic(usdc).transfer(protocolTreasury, feeProtocol);

        uint256 k = p.virtualUsdcReserve * p.virtualTokenReserve;
        uint256 newVUsdc = p.virtualUsdcReserve + netUsdc;
        uint256 newVTokens = k / newVUsdc;
        tokensOut = p.virtualTokenReserve - newVTokens;
        require(tokensOut >= minTokensOut, "Slippage");

        p.virtualUsdcReserve = newVUsdc;
        p.virtualTokenReserve = newVTokens;
        p.realUsdcReserve += netUsdc;

        LighterLaunchToken(p.token).mint(msg.sender, tokensOut);

        uint256 supply = LighterLaunchToken(p.token).totalSupply();
        if (feeRewards > 0 && supply > 0) {
            p.accRewardPerShare += (feeRewards * ACC_PRECISION) / supply;
            p.totalRewardsAccrued += feeRewards;
        }

        rewardDebt[poolId][msg.sender] =
            (LighterLaunchToken(p.token).balanceOf(msg.sender) * p.accRewardPerShare) / ACC_PRECISION;
    }

    function claimRewards(uint256 poolId) external returns (uint256 payout) {
        RewardsPool storage p = pools[poolId];
        _checkpoint(poolId, msg.sender);

        payout = pendingRewards[poolId][msg.sender];
        require(payout > 0, "Nothing to claim");
        pendingRewards[poolId][msg.sender] = 0;

        IERC20Basic(usdc).transfer(msg.sender, payout);
        emit RewardsClaimed(poolId, msg.sender, p.rewardToken, payout);
    }

    function _checkpoint(uint256 poolId, address holder) internal {
        RewardsPool storage p = pools[poolId];
        uint256 bal = LighterLaunchToken(p.token).balanceOf(holder);
        if (bal > 0) {
            uint256 accrued = (bal * p.accRewardPerShare) / ACC_PRECISION;
            uint256 debt = rewardDebt[poolId][holder];
            if (accrued > debt) {
                pendingRewards[poolId][holder] += (accrued - debt);
            }
        }
    }
}
