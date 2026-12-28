import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import {
  chmodSync,
  copyFileSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import {
  renderDualTrackCliEntry,
  renderWindowsEntry,
} from "./render-install-entry.mjs";

export const CLI_TARGETS = [
  { os: "linux", arch: "amd64" },
  { os: "linux", arch: "arm64" },
  { os: "darwin", arch: "arm64" },
  { os: "darwin", arch: "amd64" },
  { os: "windows", arch: "amd64" },
  { os: "windows", arch: "arm64" },
];

export function cliTargets(linuxOnly) {
  return linuxOnly
    ? CLI_TARGETS.filter(({ os, arch }) => os === "linux" && arch === "amd64")
    : CLI_TARGETS;
}

export const LINUX_PLATFORM_FILES = {
  "bwrap-userns-restrict": "packaging/linux/apparmor/bwrap-userns-restrict",
  "APPARMOR-COPYING": "packaging/linux/apparmor/COPYING",
  "APPARMOR-COPYRIGHT": "packaging/linux/apparmor/ubuntu-copyright",
  "APPARMOR-SOURCE.md": "packaging/linux/apparmor/README.md",
};

const sha256Hex = (buf) => createHash("sha256").update(buf).digest("hex");

export function buildBundleManifest({
  platform,
  arch,
  version,
  source,
  files,
}) {
  return {
    schema: 1,
    platform,
    arch,
    version,
    source,
    desktop: false,
    unsignedEngineering: true,
    files,
  };
}

export function buildDesktopReleaseManifest({
  version,
  releaseTag,
  source,
  signed = false,
  assets,
}) {
  if (!/^[0-9]+\.[0-9]+\.[0-9]+$/.test(version ?? "")) {
    throw new Error(`Canonical X.Y.Z version required, got: ${version}`);
  }
  if (releaseTag !== `v${version}` && releaseTag !== `v${version}-desktop`) {
    throw new Error(`Release tag mismatch: ${releaseTag}`);
  }
  if (!/^[a-f0-9]{40}$/.test(source ?? "")) {
    throw new Error(`40-hex source commit required, got: ${source}`);
  }
  const normalizedAssets = {};
  for (const [name, meta] of Object.entries(assets)) {
    normalizedAssets[name] = {
      url: `https://github.com/fased-ai/fased-app/releases/download/${releaseTag}/${name}`,
      sha256: meta.sha256,
      bytes: meta.bytes,
      os: meta.os,
      arch: meta.arch,
      kind: meta.kind,
    };
  }
  return {
    schemaVersion: 1,
    version,
    releaseTag,
    source,
    signed: Boolean(signed),
    assets: normalizedAssets,
  };
}

function inspectFile(filePath) {
  const bytes = readFileSync(filePath);
  return { sha256: sha256Hex(bytes), bytes: bytes.length };
}

function createCLIArchive(outDir, folderName, archivePath) {
  const py = [
    "import os, stat, sys, time, zipfile",
    "root_dir, folder, dest = sys.argv[1], sys.argv[2], sys.argv[3]",
    "epoch = int(os.environ.get('SOURCE_DATE_EPOCH', '1704067200'))",
    "dt = time.gmtime(max(epoch, 315532800))[:6]",
    "base = os.path.join(root_dir, folder)",
    "if dest.endswith('.tar.gz'):",
    "  import gzip, tarfile",
    "  def normalize(info):",
    "    info.uid = info.gid = 0",
    "    info.uname = info.gname = ''",
    "    info.mtime = epoch",
    "    info.mode = 0o755 if info.isdir() or info.mode & 0o111 else 0o644",
    "    return info",
    "  with open(dest, 'wb') as out, gzip.GzipFile(filename='', mode='wb', fileobj=out, mtime=epoch, compresslevel=6) as gz:",
    "    with tarfile.open(fileobj=gz, mode='w|') as tf:",
    "      tf.add(base, arcname=folder, filter=normalize)",
    "  sys.exit(0)",
    "with zipfile.ZipFile(dest, 'w', compression=zipfile.ZIP_DEFLATED) as zf:",
    "  for dirpath, dirnames, filenames in os.walk(base):",
    "    dirnames.sort()",
    "    filenames.sort()",
    "    for fn in filenames:",
    "      full = os.path.join(dirpath, fn)",
    "      rel = os.path.relpath(full, root_dir)",
    "      st = os.stat(full)",
    "      zi = zipfile.ZipInfo(rel, date_time=dt)",
    "      zi.create_system = 3",
    "      mode = 0o755 if (st.st_mode & 0o111) else 0o644",
    "      zi.external_attr = ((stat.S_IFREG | mode) << 16)",
    "      with open(full, 'rb') as fh:",
    "        zf.writestr(zi, fh.read(), compress_type=zipfile.ZIP_DEFLATED)",
  ].join("\n");
  execFileSync("python3", ["-c", py, outDir, folderName, archivePath], {
    stdio: "inherit",
  });
}

// Render both entry points from the final archive set. Signed assembly
// binds the same publication interval into the scripts and their inventory.
export function writeCLIInstallers(
  outDir,
  assets,
  release,
  targets = CLI_TARGETS,
) {
  const windows = [],
    unix = [];
  for (const { os, arch } of targets) {
    const ext = os === "linux" ? "tar.gz" : "zip";
    const name = `fased-app-${os}-${arch}.${ext}`;
    const archive = readFileSync(path.join(outDir, name));
    if (sha256Hex(archive) !== assets[name].sha256)
      throw Error("Installer target changed: " + name);
    (os === "windows" ? windows : unix).push({ os, arch, archive });
  }
  for (const [name, os, render, targets] of [
    ["install.sh", "all", renderDualTrackCliEntry, unix],
    ["install.ps1", "windows", renderWindowsEntry, windows],
  ]) {
    if (!targets.length) continue;
    const template = readFileSync(
      new URL("../" + name, import.meta.url),
      "utf8",
    );
    const output = path.join(outDir, name);
    writeFileSync(output, render(template, { ...release, targets }), {
      mode: os === "all" ? 0o755 : 0o644,
    });
    assets[name] = {
      ...inspectFile(output),
      os,
      arch: "all",
      kind: "installer",
    };
  }
}

export function main({ smokeUpgrade = false } = {}) {
  const repoRoot = process.cwd();
  const ubuntuCfg = JSON.parse(
    readFileSync(path.join(repoRoot, "release/ubuntu.json"), "utf8"),
  );
  const version = smokeUpgrade
    ? "9.9.8"
    : (process.env.FASED_RELEASE_VERSION || ubuntuCfg.version || "").trim();
  if (!/^[0-9]+\.[0-9]+\.[0-9]+$/.test(version)) {
    throw new Error(`Invalid base version: ${version}`);
  }
  const source = execFileSync("git", ["rev-parse", "HEAD"], {
    encoding: "utf8",
  }).trim();
  const releaseTag = `v${version}`;
  const outDir = path.join(
    repoRoot,
    smokeUpgrade ? ".evidence/smoke-upgrade" : ".evidence/dual-track-cli",
  );
  rmSync(outDir, { recursive: true, force: true });
  mkdirSync(outDir, { recursive: true, mode: 0o755 });

  const manifestPubKeyHex = (
    process.env.FASED_MANIFEST_PUBKEY_HEX || ""
  ).trim();
  if (manifestPubKeyHex && !/^[0-9a-fA-F]{64}$/.test(manifestPubKeyHex)) {
    throw new Error("FASED_MANIFEST_PUBKEY_HEX must be 64 hex characters");
  }
  const releaseFeeLdflags = [];
  const addFeeLdflag = (
    envKey,
    symbol,
    pattern,
    label,
    transform = (v) => v,
  ) => {
    const raw = (process.env[envKey] || "").trim();
    if (!raw) return;
    if (!pattern.test(raw)) {
      throw new Error(`${envKey} must be a valid ${label}`);
    }
    releaseFeeLdflags.push(
      `-X github.com/fased-ai/fased-app/internal/onchain.${symbol}=${transform(raw)}`,
    );
  };
  addFeeLdflag(
    "FASED_SOLANA_FEE_TREASURY",
    "FasedSolanaFeeTreasury",
    /^[1-9A-HJ-NP-Za-km-z]{32,44}$/,
    "Base58 Solana address",
  );
  addFeeLdflag(
    "FASED_HL_BUILDER_ADDRESS",
    "FasedHyperliquidBuilderAddress",
    /^0x[0-9a-fA-F]{40}$/,
    "0x EVM address",
    (v) => v.toLowerCase(),
  );
  addFeeLdflag(
    "FASED_LIGHTER_INTEGRATOR_ACCOUNT_INDEX",
    "FasedLighterIntegratorAccountIndex",
    /^[1-9][0-9]{0,14}$/,
    "positive Lighter account index",
  );
  addFeeLdflag(
    "FASED_LIGHTER_INTEGRATOR_TAKER_FEE",
    "FasedLighterIntegratorTakerFee",
    /^(?:0|[1-9][0-9]{0,2}|1000)$/,
    "Lighter taker fee ticks (0..1000)",
  );
  addFeeLdflag(
    "FASED_LIGHTER_INTEGRATOR_MAKER_FEE",
    "FasedLighterIntegratorMakerFee",
    /^(?:0|[1-9][0-9]{0,2}|1000)$/,
    "Lighter maker fee ticks (0..1000)",
  );
  addFeeLdflag(
    "FASED_POLYMARKET_BUILDER_CODE",
    "FasedPolymarketBuilderCode",
    /^[0-9a-zA-Z_-]{1,80}$/,
    "Polymarket builder code",
  );
  const ldflags = [
    "-s -w",
    `-X github.com/fased-ai/fased-app/internal/core.Version=${version}`,
    "-X github.com/fased-ai/fased-app/internal/onchain.FasedReleaseBuild=true",
    ...releaseFeeLdflags,
    ...(manifestPubKeyHex
      ? [
          `-X github.com/fased-ai/fased-app/internal/update.ManifestPubKeyHex=${manifestPubKeyHex.toLowerCase()}`,
        ]
      : []),
  ].join(" ");
  const assets = {};

  const targets = cliTargets(process.env.FASED_LINUX_X64_ONLY === "true");
  for (const { os, arch } of targets) {
    const folder = `fased-app-${os}-${arch}`;
    const stage = path.join(outDir, folder);
    mkdirSync(stage, { recursive: true, mode: 0o755 });
    const ext = os === "windows" ? ".exe" : "";
    const engineName = `fased-app${ext}`;
    const env = { ...process.env, GOOS: os, GOARCH: arch, CGO_ENABLED: "0" };

    execFileSync(
      "go",
      [
        "build",
        "-buildvcs=false",
        "-trimpath",
        "-tags",
        "fased_release",
        "-ldflags",
        ldflags,
        "-o",
        path.join(stage, engineName),
        "./cmd/fased-app",
      ],
      { env, stdio: "inherit" },
    );
    chmodSync(path.join(stage, engineName), 0o755);

    const files = {};
    files[engineName] = inspectFile(path.join(stage, engineName));

    if (os === "linux") {
      for (const [dstName, srcRel] of Object.entries(LINUX_PLATFORM_FILES)) {
        const dstPath = path.join(stage, dstName);
        copyFileSync(path.join(repoRoot, srcRel), dstPath);
        chmodSync(dstPath, 0o644);
        files[dstName] = inspectFile(dstPath);
      }
    }

    for (const legal of ["LICENSE", "NOTICE"]) {
      const dstPath = path.join(stage, legal);
      copyFileSync(path.join(repoRoot, legal), dstPath);
      chmodSync(dstPath, 0o644);
      files[legal] = inspectFile(dstPath);
    }

    const bundleManifest = buildBundleManifest({
      platform: os,
      arch,
      version,
      source,
      files,
    });
    writeFileSync(
      path.join(stage, "bundle.json"),
      JSON.stringify(bundleManifest, null, 2) + "\n",
      { mode: 0o644 },
    );

    const formats =
      os === "darwin"
        ? ["tar.gz", "zip"]
        : [os === "windows" ? "zip" : "tar.gz"];
    for (const format of formats) {
      const name = `${folder}.${format}`;
      const dest = path.join(outDir, name);
      createCLIArchive(outDir, folder, dest);
      const archive = readFileSync(dest);
      assets[name] = {
        sha256: sha256Hex(archive),
        bytes: archive.length,
        os,
        arch,
        kind: "cli",
      };
    }

    rmSync(stage, { recursive: true, force: true });
  }

  writeCLIInstallers(outDir, assets, { version }, targets);

  // Dual-track release bundles expose install.sh across Linux/macOS targets.
  const desktopManifest = buildDesktopReleaseManifest({
    version,
    releaseTag,
    source,
    signed: false,
    assets,
  });
  const manifestPath = path.join(outDir, "desktop-release-manifest.json");
  writeFileSync(manifestPath, JSON.stringify(desktopManifest, null, 2) + "\n", {
    mode: 0o644,
  });

  const sumTargets = readdirSync(outDir)
    .filter(
      (f) => f !== "SHA256SUMS.txt" && statSync(path.join(outDir, f)).isFile(),
    )
    .sort();
  const sums =
    sumTargets
      .map((f) => `${sha256Hex(readFileSync(path.join(outDir, f)))}  ${f}`)
      .join("\n") + "\n";
  writeFileSync(path.join(outDir, "SHA256SUMS.txt"), sums, { mode: 0o644 });
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  main({ smokeUpgrade: process.argv.includes("--smoke-upgrade") });
}
