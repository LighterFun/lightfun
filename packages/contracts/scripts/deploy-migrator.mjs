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
const EXPLORER_URL = process.env.LIGHTER_EVM_EXPLORER_URL || "https://evm-explorer.devnet.lighterevm.axiom.xyz";
const FACTORY = process.env.LIGHTER_EVM_UNIV2_FACTORY || "0x8e285f2aF4d4a54C24dfCE5E59692b0EC01c0088";
const WETH = process.env.LIGHTER_EVM_WETH || "0x660000000000000000000000000000000000000c";
const RAW_KEY = (
  process.env.EVM_MIGRATOR_PRIVATE_KEY ||
  process.env.DEPLOYER_PRIVATE_KEY ||
  process.env.REFILL_PRIVATE_KEY ||
  ""
).trim();
const PRIVATE_KEY = RAW_KEY ? (RAW_KEY.startsWith("0x") ? RAW_KEY : `0x${RAW_KEY}`) : "";

if (!PRIVATE_KEY || PRIVATE_KEY.length !== 66) {
  console.error(
    "Missing private key (REFILL_PRIVATE_KEY / DEPLOYER_PRIVATE_KEY / EVM_MIGRATOR_PRIVATE_KEY).",
  );
  process.exit(1);
}

const chain = defineChain({
  id: CHAIN_ID,
  name: CHAIN_ID === 19529 ? "Lighter EVM Devnet" : "Lighter EVM",
  nativeCurrency: { name: "Ether", symbol: "ETH", decimals: 18 },
  rpcUrls: { default: { http: [RPC_URL] } },
  blockExplorers: { default: { name: "Lighter EVM Explorer", url: EXPLORER_URL } },
});

const account = privateKeyToAccount(PRIVATE_KEY);
const publicClient = createPublicClient({ chain, transport: http(RPC_URL) });
const walletClient = createWalletClient({ account, chain, transport: http(RPC_URL) });

function loadArtifact(name) {
  return JSON.parse(fs.readFileSync(path.join(artifactsDir, `${name}.json`), "utf8"));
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
  return { address: receipt.contractAddress, txHash: hash };
}

async function main() {
  const chainId = await publicClient.getChainId();
  const balance = await publicClient.getBalance({ address: account.address });
  console.log(`Connected to Lighter EVM (chainId=${chainId})`);
  console.log(`Migrator/Deployer: ${account.address}`);
  console.log(`Balance:           ${formatEther(balance)} ETH`);

  if (balance === 0n) {
    console.error(`\nZero ETH balance! Claim Devnet ETH for ${account.address} at https://faucet.devnet.lighterevm.axiom.xyz`);
    process.exit(1);
  }

  const migrator = await deployContract("LightFunMigrator", [FACTORY, WETH]);
  const router = await deployContract("LightFunSwapRouter", [WETH]);

  fs.mkdirSync(deploymentsDir, { recursive: true });
  const out = {
    network: chainId === 19529 ? "lighter-evm-devnet" : "lighter-evm-mainnet",
    chainId,
    rpcUrl: RPC_URL,
    explorerUrl: EXPLORER_URL,
    deployedAt: new Date().toISOString(),
    owner: account.address,
    factory: FACTORY,
    weth: WETH,
    contracts: {
      LightFunMigrator: migrator,
      LightFunSwapRouter: router,
    },
  };

  const outFile = path.join(deploymentsDir, `migrator-${chainId}.json`);
  fs.writeFileSync(outFile, JSON.stringify(out, null, 2));
  console.log(`\nSaved deployment manifest to ${outFile}`);
  console.log(`\nAdd to .env:`);
  console.log(`EVM_MIGRATOR_CONTRACT=${migrator.address}`);
  console.log(`EVM_SWAP_ROUTER_CONTRACT=${router.address}`);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
