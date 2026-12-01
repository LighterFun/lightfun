import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import solc from "solc";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, "..");
const srcDir = path.join(rootDir, "src");
const artifactsDir = path.join(rootDir, "artifacts");

function collectSolFiles(dir, base = dir) {
  const out = {};
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      Object.assign(out, collectSolFiles(full, base));
    } else if (entry.name.endsWith(".sol")) {
      const rel = path.relative(base, full).replace(/\\/g, "/");
      out[rel] = { content: fs.readFileSync(full, "utf8") };
    }
  }
  return out;
}

const sources = collectSolFiles(srcDir);

const input = {
  language: "Solidity",
  sources,
  settings: {
    viaIR: true,
    optimizer: { enabled: true, runs: 200 },
    evmVersion: "cancun",
    outputSelection: {
      "*": {
        "*": ["abi", "evm.bytecode.object"],
      },
    },
  },
};

const output = JSON.parse(solc.compile(JSON.stringify(input)));

let hasErrors = false;
if (output.errors) {
  for (const err of output.errors) {
    if (err.severity === "error") {
      hasErrors = true;
      console.error(err.formattedMessage);
    } else {
      console.warn(err.formattedMessage);
    }
  }
}

if (hasErrors) {
  process.exit(1);
}

fs.mkdirSync(artifactsDir, { recursive: true });
let compiledCount = 0;

for (const [file, contracts] of Object.entries(output.contracts || {})) {
  for (const [name, artifact] of Object.entries(contracts)) {
    const outPath = path.join(artifactsDir, `${name}.json`);
    fs.writeFileSync(
      outPath,
      JSON.stringify(
        {
          contractName: name,
          sourceName: file,
          abi: artifact.abi,
          bytecode: artifact.evm?.bytecode?.object ? `0x${artifact.evm.bytecode.object}` : "0x",
        },
        null,
        2,
      ),
    );
    compiledCount++;
  }
}

console.log(`Compiled ${compiledCount} Lighter EVM contract artifacts to ${artifactsDir}`);
