import type { EvmIndexedPool, EvmPublicConfig } from "./api";

const SEL_QUOTE_EXACT_IN = "9a69ae32"; // quoteExactIn(address[],address,uint256)
const SEL_BUY_TOKEN = "26fbbee8"; // buyToken(address[],address,uint256,uint256,address,uint256)
const SEL_SELL_TOKEN_FOR_ETH = "453789ce"; // sellTokenForETH(address[],address,uint256,uint256,address,uint256)
const SEL_BALANCE_OF = "70a08231"; // balanceOf(address)
const SEL_ALLOWANCE = "dd62ed3e"; // allowance(address,address)
const SEL_APPROVE = "095ea7b3"; // approve(address,uint256)

const MAX_UINT256 = (1n << 256n) - 1n;
const ETH_GAS_BUFFER_WEI = 500_000_000_000_000n; // 0.0005 ETH kept for gas when splitting ETH+WETH

interface EthereumProvider {
  request: (args: { method: string; params?: unknown[] }) => Promise<unknown>;
}

function getProvider(): EthereumProvider {
  const eth = (window as unknown as { ethereum?: EthereumProvider }).ethereum;
  if (!eth || typeof eth.request !== "function") {
    throw new Error("No EVM wallet detected (install MetaMask or Rabby)");
  }
  return eth;
}

function padHex32(hexNoPrefix: string): string {
  return hexNoPrefix.toLowerCase().padStart(64, "0");
}

function padAddr(addr: string): string {
  return padHex32(addr.replace(/^0x/i, ""));
}

function padUint(val: bigint): string {
  if (val < 0n) throw new Error("Negative uint256");
  return padHex32(val.toString(16));
}

function encodeAddrArray(addrs: string[]): string {
  return padUint(BigInt(addrs.length)) + addrs.map(padAddr).join("");
}

export function parseUnits(input: string, decimals = 18): bigint {
  const clean = input.trim();
  if (!clean || !/^\d+(\.\d+)?$/.test(clean)) return 0n;
  const [whole, frac = ""] = clean.split(".");
  const paddedFrac = frac.slice(0, decimals).padEnd(decimals, "0");
  const combined = `${whole}${paddedFrac}`.replace(/^0+/, "") || "0";
  return BigInt(combined);
}

export function formatUnits(wei: bigint, decimals = 18): number {
  if (wei <= 0n) return 0;
  const s = wei.toString().padStart(decimals + 1, "0");
  const whole = s.slice(0, s.length - decimals);
  const frac = s.slice(s.length - decimals);
  return Number(`${whole}.${frac}`);
}

export function fmtEthCompact(eth: number): string {
  if (!Number.isFinite(eth) || eth <= 0) return "0";
  if (eth >= 100) return eth.toFixed(2);
  if (eth >= 1) return Number(eth.toFixed(4)).toString();
  if (eth >= 0.0001) return Number(eth.toFixed(5)).toString();
  return eth.toExponential(2);
}

async function rpcCall<T>(rpcUrl: string, method: string, params: unknown[]): Promise<T> {
  const res = await fetch(rpcUrl, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }),
  });
  if (!res.ok) throw new Error(`Network error (${res.status})`);
  const body = (await res.json()) as { result?: T; error?: { message?: string } };
  if (body.error) throw new Error(body.error.message || "Contract call failed");
  return body.result as T;
}

export async function readEvmWalletBalances(
  rpcUrl: string,
  walletAddress: string,
  wethAddress: string,
  tokenAddress: string,
  tokenDecimals = 18,
): Promise<{
  nativeEthWei: bigint;
  nativeEth: number;
  wethWei: bigint;
  weth: number;
  tokenWei: bigint;
  tokenBalance: number;
}> {
  const isWethToken = tokenAddress.toLowerCase() === wethAddress.toLowerCase();
  const balData = `0x${SEL_BALANCE_OF}${padAddr(walletAddress)}`;

  const [ethHex, wethHex, tokHex] = await Promise.all([
    rpcCall<string>(rpcUrl, "eth_getBalance", [walletAddress, "latest"]).catch(() => "0x0"),
    rpcCall<string>(rpcUrl, "eth_call", [{ to: wethAddress, data: balData }, "latest"]).catch(() => "0x0"),
    isWethToken
      ? Promise.resolve("0x0")
      : rpcCall<string>(rpcUrl, "eth_call", [{ to: tokenAddress, data: balData }, "latest"]).catch(() => "0x0"),
  ]);

  const nativeEthWei = hexToBigInt(ethHex);
  const wethWei = hexToBigInt(wethHex);
  const tokenWei = isWethToken ? wethWei : hexToBigInt(tokHex);

  return {
    nativeEthWei,
    nativeEth: formatUnits(nativeEthWei, 18),
    wethWei,
    weth: formatUnits(wethWei, 18),
    tokenWei,
    tokenBalance: formatUnits(tokenWei, tokenDecimals),
  };
}

function hexToBigInt(hex: string | undefined): bigint {
  if (!hex || hex === "0x" || hex === "0x0") return 0n;
  try {
    return BigInt(hex);
  } catch {
    return 0n;
  }
}

/**
 * Finds the best UniV2 pool path between WETH and `tokenAddress` (direct 1-hop or 2-hop via intermediate pool).
 * Returns pairs ordered for BUY (WETH -> tokenAddress). Reverse for SELL (tokenAddress -> WETH).
 */
export function resolveBuyPairsPath(
  tokenAddress: string,
  wethAddress: string,
  tokenPools: EvmIndexedPool[],
  allPoolsFallback?: EvmIndexedPool[],
): string[] {
  const target = tokenAddress.toLowerCase();
  const weth = wethAddress.toLowerCase();
  if (target === weth) return [];

  // 1-hop direct pool: WETH <-> target
  const direct = tokenPools
    .filter((p) => {
      const a = p.token0.toLowerCase();
      const b = p.token1.toLowerCase();
      return (a === weth && b === target) || (b === weth && a === target);
    })
    .sort((a, b) => b.liquidityUsd - a.liquidityUsd)[0];

  if (direct) return [direct.address];

  // 2-hop via intermediate token (e.g., WETH <-> TKA <-> TKB)
  const poolUniverse = allPoolsFallback && allPoolsFallback.length > 0 ? allPoolsFallback : tokenPools;
  for (const secondLeg of tokenPools) {
    const a = secondLeg.token0.toLowerCase();
    const b = secondLeg.token1.toLowerCase();
    const mid = a === target ? b : b === target ? a : "";
    if (!mid || mid === weth) continue;

    const firstLeg = poolUniverse.find((p) => {
      const p0 = p.token0.toLowerCase();
      const p1 = p.token1.toLowerCase();
      return (p0 === weth && p1 === mid) || (p1 === weth && p0 === mid);
    });
    if (firstLeg) {
      return [firstLeg.address, secondLeg.address];
    }
  }

  return [];
}

export async function quoteRouterExactIn(
  rpcUrl: string,
  routerAddress: string,
  pairs: string[],
  tokenIn: string,
  amountInWei: bigint,
): Promise<bigint> {
  if (!routerAddress || pairs.length === 0 || amountInWei <= 0n) return 0n;
  const data =
    `0x${SEL_QUOTE_EXACT_IN}` +
    padUint(96n) + // 3 head words = 0x60
    padAddr(tokenIn) +
    padUint(amountInWei) +
    encodeAddrArray(pairs);

  const raw = await rpcCall<string>(rpcUrl, "eth_call", [{ to: routerAddress, data }, "latest"]);
  if (!raw || raw.length < 66) return 0n;
  return BigInt("0x" + raw.slice(2, 66));
}

export async function ensureLighterEvmNetwork(cfg: EvmPublicConfig): Promise<void> {
  const eth = getProvider();
  const targetHex = `0x${cfg.chainId.toString(16)}`;
  const currentHex = String(await eth.request({ method: "eth_chainId" })).toLowerCase();
  if (currentHex === targetHex.toLowerCase()) return;

  try {
    await eth.request({
      method: "wallet_switchEthereumChain",
      params: [{ chainId: targetHex }],
    });
  } catch (err) {
    const code = (err as { code?: number })?.code;
    if (code === 4902 || code === -32603) {
      await eth.request({
        method: "wallet_addEthereumChain",
        params: [
          {
            chainId: targetHex,
            chainName: cfg.networkName || "Lighter EVM Devnet",
            nativeCurrency: { name: "Ether", symbol: "ETH", decimals: 18 },
            rpcUrls: [cfg.rpcUrl],
            blockExplorerUrls: [cfg.explorerUrl],
          },
        ],
      });
    } else {
      throw err;
    }
  }
}

async function ensureAllowance(
  rpcUrl: string,
  tokenAddress: string,
  owner: string,
  spender: string,
  neededWei: bigint,
  onStatus?: (msg: string) => void,
): Promise<void> {
  if (neededWei <= 0n) return;
  const allowData = `0x${SEL_ALLOWANCE}${padAddr(owner)}${padAddr(spender)}`;
  const raw = await rpcCall<string>(rpcUrl, "eth_call", [{ to: tokenAddress, data: allowData }, "latest"]);
  const current = hexToBigInt(raw);
  if (current >= neededWei) return;

  onStatus?.("Approve token in wallet...");
  const eth = getProvider();
  const approveData = `0x${SEL_APPROVE}${padAddr(spender)}${padUint(MAX_UINT256)}`;
  const txHash = (await eth.request({
    method: "eth_sendTransaction",
    params: [{ from: owner, to: tokenAddress, data: approveData }],
  })) as string;
  onStatus?.("Confirming approval...");
  await waitForEvmReceipt(rpcUrl, txHash);
}

export async function waitForEvmReceipt(rpcUrl: string, txHash: string, timeoutMs = 45_000): Promise<void> {
  const started = Date.now();
  while (Date.now() - started < timeoutMs) {
    const rec = await rpcCall<{ status?: string } | null>(rpcUrl, "eth_getTransactionReceipt", [txHash]).catch(
      () => null,
    );
    if (rec && rec.status) {
      if (rec.status !== "0x1") {
        throw new Error("Transaction reverted on-chain");
      }
      return;
    }
    await new Promise((r) => setTimeout(r, 700));
  }
  throw new Error("Transaction confirmation timed out");
}

/**
 * Computes optimal split between native ETH and wallet WETH so user never manually wraps:
 * 1) If native ETH (minus tiny gas reserve) covers `totalWei`, uses 100% native ETH (0 approvals, 1 tx).
 * 2) Otherwise automatically uses available native ETH + pulls the remainder from wallet WETH seamlessly.
 */
export function computeEthWethSplit(
  totalWei: bigint,
  nativeEthWei: bigint,
  wethWei: bigint,
): { ethValueWei: bigint; wethFromWalletWei: bigint; sufficient: boolean } {
  const spendableNative = nativeEthWei > ETH_GAS_BUFFER_WEI ? nativeEthWei - ETH_GAS_BUFFER_WEI : 0n;
  if (spendableNative >= totalWei) {
    return { ethValueWei: totalWei, wethFromWalletWei: 0n, sufficient: true };
  }
  const neededFromWeth = totalWei - spendableNative;
  if (wethWei >= neededFromWeth) {
    return { ethValueWei: spendableNative, wethFromWalletWei: neededFromWeth, sufficient: true };
  }
  // If user has enough WETH alone (e.g. tiny native ETH for gas only)
  if (wethWei >= totalWei) {
    return { ethValueWei: 0n, wethFromWalletWei: totalWei, sufficient: true };
  }
  return { ethValueWei: spendableNative, wethFromWalletWei: wethWei, sufficient: false };
}

export async function executeEvmBuy(params: {
  cfg: EvmPublicConfig;
  walletAddress: string;
  pairs: string[];
  tokenOut: string;
  totalEthWei: bigint;
  nativeEthWei: bigint;
  wethWei: bigint;
  slippageBps?: number;
  onStatus?: (msg: string) => void;
}): Promise<string> {
  const { cfg, walletAddress, pairs, tokenOut, totalEthWei, nativeEthWei, wethWei, slippageBps = 250, onStatus } = params;
  if (!cfg.swapRouterContract) {
    throw new Error("Swap router is not deployed yet");
  }
  if (pairs.length === 0) {
    throw new Error("No active liquidity route to ETH for this token");
  }
  if (totalEthWei <= 0n) {
    throw new Error("Enter a positive amount");
  }

  const split = computeEthWethSplit(totalEthWei, nativeEthWei, wethWei);
  if (!split.sufficient) {
    throw new Error("Insufficient ETH / WETH balance (claim free Devnet ETH in Faucet)");
  }

  await ensureLighterEvmNetwork(cfg);

  if (split.wethFromWalletWei > 0n) {
    await ensureAllowance(
      cfg.rpcUrl,
      cfg.wethAddress,
      walletAddress,
      cfg.swapRouterContract,
      split.wethFromWalletWei,
      onStatus,
    );
  }

  const quotedOut = await quoteRouterExactIn(cfg.rpcUrl, cfg.swapRouterContract, pairs, cfg.wethAddress, totalEthWei);
  const minOut = quotedOut > 0n ? (quotedOut * BigInt(10_000 - slippageBps)) / 10_000n : 1n;
  const deadline = BigInt(Math.floor(Date.now() / 1000) + 600);

  const data =
    `0x${SEL_BUY_TOKEN}` +
    padUint(192n) + // 6 head words = 0xc0
    padAddr(tokenOut) +
    padUint(split.wethFromWalletWei) +
    padUint(minOut) +
    padAddr(walletAddress) +
    padUint(deadline) +
    encodeAddrArray(pairs);

  onStatus?.("Confirm Buy in wallet...");
  const eth = getProvider();
  const txHash = (await eth.request({
    method: "eth_sendTransaction",
    params: [
      {
        from: walletAddress,
        to: cfg.swapRouterContract,
        value: `0x${split.ethValueWei.toString(16)}`,
        data,
      },
    ],
  })) as string;

  onStatus?.("Confirming trade...");
  await waitForEvmReceipt(cfg.rpcUrl, txHash);
  return txHash;
}

export async function executeEvmSell(params: {
  cfg: EvmPublicConfig;
  walletAddress: string;
  buyPairs: string[];
  tokenIn: string;
  amountInWei: bigint;
  slippageBps?: number;
  onStatus?: (msg: string) => void;
}): Promise<string> {
  const { cfg, walletAddress, buyPairs, tokenIn, amountInWei, slippageBps = 250, onStatus } = params;
  if (!cfg.swapRouterContract) {
    throw new Error("Swap router is not deployed yet");
  }
  const sellPairs = [...buyPairs].reverse();
  if (sellPairs.length === 0) {
    throw new Error("No active liquidity route to ETH for this token");
  }
  if (amountInWei <= 0n) {
    throw new Error("Enter a positive amount");
  }

  await ensureLighterEvmNetwork(cfg);

  await ensureAllowance(cfg.rpcUrl, tokenIn, walletAddress, cfg.swapRouterContract, amountInWei, onStatus);

  const quotedEthOut = await quoteRouterExactIn(cfg.rpcUrl, cfg.swapRouterContract, sellPairs, tokenIn, amountInWei);
  const minEthOut = quotedEthOut > 0n ? (quotedEthOut * BigInt(10_000 - slippageBps)) / 10_000n : 1n;
  const deadline = BigInt(Math.floor(Date.now() / 1000) + 600);

  const data =
    `0x${SEL_SELL_TOKEN_FOR_ETH}` +
    padUint(192n) + // 6 head words = 0xc0
    padAddr(tokenIn) +
    padUint(amountInWei) +
    padUint(minEthOut) +
    padAddr(walletAddress) +
    padUint(deadline) +
    encodeAddrArray(sellPairs);

  onStatus?.("Confirm Sell in wallet...");
  const eth = getProvider();
  const txHash = (await eth.request({
    method: "eth_sendTransaction",
    params: [
      {
        from: walletAddress,
        to: cfg.swapRouterContract,
        value: "0x0",
        data,
      },
    ],
  })) as string;

  onStatus?.("Confirming trade...");
  await waitForEvmReceipt(cfg.rpcUrl, txHash);
  return txHash;
}
