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
      ]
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
