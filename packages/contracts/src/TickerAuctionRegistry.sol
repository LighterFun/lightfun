// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

interface IERC20Quote {
    function transfer(address to, uint256 amount) external returns (bool);
    function transferFrom(address from, address to, uint256 amount) external returns (bool);
}

/// @title TickerAuctionRegistry
/// @notice HIP-1 style Dutch auction registry for unique spot/core tickers on Lighter EVM.
///         Routes configurable share of winning bid directly into token backing/liquidity.
contract TickerAuctionRegistry {
    address public immutable quoteToken; // USDC
    address public immutable treasury;

    struct Auction {
        string ticker;
        uint256 startPrice;
        uint256 floorPrice;
        uint64 startedAt;
        uint64 endsAt;
        uint8 routeToMarginPct;
        address winner;
        uint256 paidPrice;
        bool claimed;
    }

    uint256 public auctionCount;
    mapping(uint256 => Auction) public auctions;
    mapping(bytes32 => bool) public tickerReserved;

    event AuctionCreated(uint256 indexed id, string ticker, uint256 startPrice, uint256 floorPrice, uint64 endsAt);
    event TickerClaimed(uint256 indexed id, string ticker, address indexed winner, uint256 paidPrice, uint256 marginRouted);

    constructor(address _quoteToken, address _treasury) {
        quoteToken = _quoteToken;
        treasury = _treasury;
    }

    function createAuction(
        string calldata ticker,
        uint256 startPrice,
        uint256 floorPrice,
        uint64 durationSeconds,
        uint8 routeToMarginPct
    ) external returns (uint256 id) {
        bytes32 key = keccak256(bytes(ticker));
        require(!tickerReserved[key], "Ticker already exists");
        require(startPrice >= floorPrice && durationSeconds >= 300, "Invalid params");
        require(routeToMarginPct <= 100, "Invalid pct");

        tickerReserved[key] = true;
        id = ++auctionCount;

        uint64 nowTs = uint64(block.timestamp);
        auctions[id] = Auction({
            ticker: ticker,
            startPrice: startPrice,
            floorPrice: floorPrice,
            startedAt: nowTs,
            endsAt: nowTs + durationSeconds,
            routeToMarginPct: routeToMarginPct,
            winner: address(0),
            paidPrice: 0,
            claimed: false
        });

        emit AuctionCreated(id, ticker, startPrice, floorPrice, nowTs + durationSeconds);
    }

    function currentPrice(uint256 id) public view returns (uint256) {
        Auction storage a = auctions[id];
        if (block.timestamp <= a.startedAt) return a.startPrice;
        if (block.timestamp >= a.endsAt) return a.floorPrice;
        uint256 elapsed = block.timestamp - a.startedAt;
        uint256 duration = a.endsAt - a.startedAt;
        uint256 drop = ((a.startPrice - a.floorPrice) * elapsed) / duration;
        return a.startPrice - drop;
    }

    function claimTicker(uint256 id, address marginVault) external returns (uint256 price) {
        Auction storage a = auctions[id];
        require(!a.claimed && a.startedAt > 0, "Not claimable");
        price = currentPrice(id);

        a.claimed = true;
        a.winner = msg.sender;
        a.paidPrice = price;

        IERC20Quote(quoteToken).transferFrom(msg.sender, address(this), price);

        uint256 marginShare = (price * a.routeToMarginPct) / 100;
        uint256 treasuryShare = price - marginShare;
        if (marginShare > 0) {
            IERC20Quote(quoteToken).transfer(marginVault != address(0) ? marginVault : msg.sender, marginShare);
        }
        if (treasuryShare > 0) {
            IERC20Quote(quoteToken).transfer(treasury, treasuryShare);
        }

        emit TickerClaimed(id, a.ticker, msg.sender, price, marginShare);
    }
}
