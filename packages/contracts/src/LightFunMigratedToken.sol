// SPDX-License-Identifier: MIT
pragma solidity ^0.8.24;

/// @title LightFunMigratedToken
/// @notice Standard, immutable ERC-20 deployed during L2 -> Lighter EVM migration.
///         Minting is strictly restricted to the LightFunMigrator contract during the
///         migration window and permanently disabled once finalize() completes.
contract LightFunMigratedToken {
    string public name;
    string public symbol;
    uint8 public constant decimals = 18;
    uint256 public totalSupply;

    address public immutable migrator;
    bool public mintingFinished;

    mapping(address => uint256) public balanceOf;
    mapping(address => mapping(address => uint256)) public allowance;

    event Transfer(address indexed from, address indexed to, uint256 value);
    event Approval(address indexed owner, address indexed spender, uint256 value);
    event MintingFinished(uint256 finalSupply);

    error OnlyMigrator();
    error MintingClosed();
    error ZeroAddress();
    error InsufficientBalance();
    error InsufficientAllowance();

    modifier onlyMigrator() {
        if (msg.sender != migrator) revert OnlyMigrator();
        _;
    }

    constructor(string memory _name, string memory _symbol, address _migrator) {
        if (_migrator == address(0)) revert ZeroAddress();
        name = _name;
        symbol = _symbol;
        migrator = _migrator;
    }

    function approve(address spender, uint256 amount) external returns (bool) {
        allowance[msg.sender][spender] = amount;
        emit Approval(msg.sender, spender, amount);
        return true;
    }

    function transfer(address to, uint256 amount) external returns (bool) {
        _transfer(msg.sender, to, amount);
        return true;
    }

    function transferFrom(address from, address to, uint256 amount) external returns (bool) {
        uint256 allowed = allowance[from][msg.sender];
        if (allowed != type(uint256).max) {
            if (allowed < amount) revert InsufficientAllowance();
            unchecked {
                allowance[from][msg.sender] = allowed - amount;
            }
        }
        _transfer(from, to, amount);
        return true;
    }

    function mint(address to, uint256 amount) external onlyMigrator {
        if (mintingFinished) revert MintingClosed();
        if (to == address(0)) revert ZeroAddress();
        if (amount == 0) return;
        totalSupply += amount;
        unchecked {
            balanceOf[to] += amount;
        }
        emit Transfer(address(0), to, amount);
    }

    function finishMinting() external onlyMigrator {
        if (mintingFinished) revert MintingClosed();
        mintingFinished = true;
        emit MintingFinished(totalSupply);
    }

    function _transfer(address from, address to, uint256 amount) internal {
        if (to == address(0)) revert ZeroAddress();
        if (balanceOf[from] < amount) revert InsufficientBalance();
        unchecked {
            balanceOf[from] -= amount;
            balanceOf[to] += amount;
        }
        emit Transfer(from, to, amount);
    }
}
