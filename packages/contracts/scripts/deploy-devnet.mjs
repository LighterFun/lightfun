import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createPublicClient, createWalletClient, defineChain, formatEther, http } from "viem";
import { privateKeyToAccount } from "viem/accounts";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, "..");
const artifactsDir = path.join(rootDir, "artifacts");
const deploymentsDir = path.join(rootDir, "deployments");

const RPC_URL = process.env.LIGHTER_EVM_RPC_URL || "https://evm-rpc.devnet.lighterevm.axiom.xyz";
const CHAIN_ID = Number(process.env.LIGHTER_EVM_CHAIN_ID || 19529);
const EXPLORER_URL = "https://evm-explorer.devnet.lighterevm.axiom.xyz";
const DEVNET_WUSDC =
  process.env.LIGHTER_DEVNET_WUSDC || "0x10846f5B52bf7962FaBAC54EbBf981A03acdBE1a";
const PRIVATE_KEY = process.env.DEPLOYER_PRIVATE_KEY;

if (!PRIVATE_KEY || !PRIVATE_KEY.startsWith("0x")) {
  console.error(
    "Missing DEPLOYER_PRIVATE_KEY (0x...). Fund an address at https://faucet.devnet.lighterevm.axiom.xyz and set DEPLOYER_PRIVATE_KEY.",
  );
  process.exit(1);
}

const lighterEvmDevnet = defineChain({
  id: CHAIN_ID,
  name: "Lighter EVM Devnet",
  nativeCurrency: { name: "Ether", symbol: "ETH", decimals: 18 },
  rpcUrls: { default: { http: [RPC_URL] } },
  blockExplorers: { default: { name: "Lighter EVM Explorer", url: EXPLORER_URL } },
});

const account = privateKeyToAccount(PRIVATE_KEY);
const publicClient = createPublicClient({ chain: lighterEvmDevnet, transport: http(RPC_URL) });
const walletClient = createWalletClient({
  account,
  chain: lighterEvmDevnet,
  transport: http(RPC_URL),
});

function loadArtifact(name) {
  const raw = fs.readFileSync(path.join(artifactsDir, `${name}.json`), "utf8");
  return JSON.parse(raw);
}

async function deployContract(name, args) {
  const art = loadArtifact(name);
  console.log(`\nDeploying ${name}...`);
  const hash = await walletClient.deployContract({
    abi: art.abi,
    bytecode: art.bytecode,
    args,
  });
  console.log(`  tx: ${EXPLORER_URL}/tx/${hash}`);
  const receipt = await publicClient.waitForTransactionReceipt({ hash });
  if (!receipt.contractAddress) {
    throw new Error(`Deployment failed for ${name}`);
  }
  console.log(`  address: ${receipt.contractAddress}`);
  console.log(`  explorer: ${EXPLORER_URL}/address/${receipt.contractAddress}`);
  return { address: receipt.contractAddress, txHash: hash };
}

async function main() {
  const chainId = await publicClient.getChainId();
  const balance = await publicClient.getBalance({ address: account.address });
  console.log(`Connected to Lighter EVM Devnet (chainId=${chainId})`);
  console.log(`Deployer: ${account.address}`);
  console.log(`Balance:  ${formatEther(balance)} ETH`);

  if (balance === 0n) {
    console.error(
      `\nZero ETH balance! Claim Devnet ETH for ${account.address} at https://faucet.devnet.lighterevm.axiom.xyz`,
    );
    process.exit(1);
  }

  const treasury = process.env.PROTOCOL_TREASURY || account.address;

  const perpPad = await deployContract("PerpBackedLaunchpad", [DEVNET_WUSDC, treasury]);
  const rewardsPad = await deployContract("ClassicSpotRewardsLaunchpad", [DEVNET_WUSDC, treasury]);
  const tickerReg = await deployContract("TickerAuctionRegistry", [DEVNET_WUSDC, treasury]);

  fs.mkdirSync(deploymentsDir, { recursive: true });
  const out = {
    network: "lighter-evm-devnet",
    chainId,
    rpcUrl: RPC_URL,
    explorerUrl: EXPLORER_URL,
    deployedAt: new Date().toISOString(),
    deployer: account.address,
    treasury,
    usdc: DEVNET_WUSDC,
    precompiles: {
      readCore: "0x6600000000000000000000000000000000000000",
      evmInteropManager: "0x6600000000000000000000000000000000000001",
      evmToCoreEntrypoint: "0x6600000000000000000000000000000000000009",
    },
    contracts: {
      PerpBackedLaunchpad: perpPad,
      ClassicSpotRewardsLaunchpad: rewardsPad,
      TickerAuctionRegistry: tickerReg,
    },
  };

  const outFile = path.join(deploymentsDir, `devnet-${chainId}.json`);
  fs.writeFileSync(outFile, JSON.stringify(out, null, 2));
  console.log(`\nSaved deployment manifest to ${outFile}`);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
