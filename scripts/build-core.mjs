import { execFileSync } from "node:child_process";
import { mkdir } from "node:fs/promises";

const args = process.argv.slice(2);
const versions = args.filter((a) => a.startsWith("--version="));
if (versions.length > 1 || args.some((a) => !a.startsWith("--version="))) {
  throw Error("Invalid core build option");
}
const version = versions[0]?.slice("--version=".length);
if (version && !/^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$/.test(version)) {
  throw Error("Invalid release version");
}
const manifestPubKeyHex = (process.env.FASED_MANIFEST_PUBKEY_HEX || "").trim();
if (manifestPubKeyHex && !/^[0-9a-fA-F]{64}$/.test(manifestPubKeyHex)) {
  throw Error("FASED_MANIFEST_PUBKEY_HEX must be 64 hex characters");
}

function resolveReleaseFeeLdflags(env) {
  const out = [];
  const add = (envKey, symbol, pattern, label, transform = (v) => v) => {
    const raw = (env[envKey] || "").trim();
    if (!raw) return;
    if (!pattern.test(raw)) {
      throw Error(`${envKey} must be a valid ${label}`);
    }
    out.push(
      `-X github.com/fased-ai/fased-app/internal/onchain.${symbol}=${transform(raw)}`,
    );
  };
  add(
    "FASED_SOLANA_FEE_TREASURY",
    "FasedSolanaFeeTreasury",
    /^[1-9A-HJ-NP-Za-km-z]{32,44}$/,
    "Base58 Solana address",
  );
  add(
    "FASED_HL_BUILDER_ADDRESS",
    "FasedHyperliquidBuilderAddress",
    /^0x[0-9a-fA-F]{40}$/,
    "0x EVM address",
    (v) => v.toLowerCase(),
  );
  add(
    "FASED_LIGHTER_INTEGRATOR_ACCOUNT_INDEX",
    "FasedLighterIntegratorAccountIndex",
    /^[1-9][0-9]{0,14}$/,
    "positive Lighter account index",
  );
  add(
    "FASED_LIGHTER_INTEGRATOR_TAKER_FEE",
    "FasedLighterIntegratorTakerFee",
    /^(?:0|[1-9][0-9]{0,2}|1000)$/,
    "Lighter taker fee ticks (0..1000)",
  );
  add(
    "FASED_LIGHTER_INTEGRATOR_MAKER_FEE",
    "FasedLighterIntegratorMakerFee",
    /^(?:0|[1-9][0-9]{0,2}|1000)$/,
    "Lighter maker fee ticks (0..1000)",
  );
  add(
    "FASED_NEAR_INTENTS_FEE_RECIPIENT",
    "FasedNearIntentsFeeRecipient",
    /^(?:0x[0-9a-fA-F]{40}|[a-z0-9][a-z0-9._-]{1,63})$/,
    "0x EVM address or NEAR account ID",
    (v) => v.toLowerCase(),
  );
  add(
    "FASED_POLYMARKET_BUILDER_CODE",
    "FasedPolymarketBuilderCode",
    /^[0-9a-zA-Z_-]{1,80}$/,
    "Polymarket builder code",
  );
  add(
    "FASED_CLOUD_PROXY_URL",
    "FasedCloudProxyURL",
    /^https:\/\/[a-zA-Z0-9.-]+(?::[0-9]{1,5})?(?:\/[a-zA-Z0-9._~/-]*)?$/,
    "HTTPS cloud proxy URL",
  );
  return out;
}

const releaseFeeFlags = resolveReleaseFeeLdflags(process.env);

function resolveDevVersion() {
  try {
    const described = execFileSync(
      "git",
      [
        "describe",
        "--tags",
        "--abbrev=7",
        "--match",
        "v[0-9]*.[0-9]*.[0-9]*",
        "HEAD",
      ],
      { encoding: "utf8", stdio: ["ignore", "pipe", "ignore"] },
    ).trim();
    const tagMatch = /^v([0-9]+\.[0-9]+\.[0-9]+)(?:$|-)/.exec(described);
    if (!tagMatch) return "";
    const sha = execFileSync("git", ["rev-parse", "--short=7", "HEAD"], {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
    if (!/^[0-9a-f]{7,12}$/i.test(sha)) return "";
    const candidate = `${tagMatch[1]}-dev+${sha.toLowerCase()}`;
    return /^[0-9]+\.[0-9]+\.[0-9]+-dev\+[0-9a-f]{7,12}$/.test(candidate)
      ? candidate
      : "";
  } catch {
    return "";
  }
}

const devVersion = version ? "" : resolveDevVersion();

await mkdir(".evidence/bin", { recursive: true });
const flags = [
  "-s",
  "-w",
  ...(manifestPubKeyHex
    ? [
        `-X github.com/fased-ai/fased-app/internal/update.ManifestPubKeyHex=${manifestPubKeyHex.toLowerCase()}`,
      ]
    : []),
  ...(version
    ? [
        `-X github.com/fased-ai/fased-app/internal/core.Version=${version}`,
        `-X github.com/fased-ai/fased-app/internal/onchain.FasedReleaseBuild=true`,
        ...releaseFeeFlags,
      ]
    : devVersion
      ? [`-X github.com/fased-ai/fased-app/internal/core.Version=${devVersion}`]
      : []),
];
execFileSync(
  "go",
  [
    "build",
    "-buildvcs=false",
    "-trimpath",
    ...(version ? ["-tags", "fased_release"] : []),
    "-ldflags",
    flags.join(" "),
    "-o",
    `.evidence/bin/fased-app${process.platform === "win32" ? ".exe" : ""}`,
    "./cmd/fased-app",
  ],
  { stdio: "inherit", env: process.env },
);
