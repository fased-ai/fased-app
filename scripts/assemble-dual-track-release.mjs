import {
  createHash,
  createPrivateKey,
  createPublicKey,
  sign as cryptoSign,
  verify as cryptoVerify,
} from "node:crypto";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  writeFileSync,
} from "node:fs";
import path from "node:path";
import { signReleaseRpms } from "./signing-helpers.mjs";
import {
  appImageRuntimes,
  rpmArch,
  rpmVersion,
} from "./linux-desktop-package.mjs";
import { pathToFileURL } from "node:url";
import {
  CLI_TARGETS,
  writeCLIInstallers,
  buildDesktopReleaseManifest,
} from "./build-dual-track-cli.mjs";
import { verifyChecksumsAndManifest } from "./smoke-dual-track-installers.mjs";

const sha256Hex = (buf) => createHash("sha256").update(buf).digest("hex");

function loadEd25519PrivateKey(privateKeyInput) {
  const raw = String(privateKeyInput || "").trim();
  if (!raw) {
    throw new Error("Ed25519 signing key is empty");
  }
  let keyObj;
  if (raw.includes("BEGIN")) {
    keyObj = createPrivateKey(raw);
  } else {
    const compact = raw.replace(/\s+/g, "");
    let seed;
    if (/^[0-9a-fA-F]{64}$/.test(compact)) {
      seed = Buffer.from(compact, "hex");
    } else {
      seed = Buffer.from(compact, "base64");
    }
    if (seed.length !== 32) {
      throw new Error(
        "Ed25519 signing key must be PEM PKCS8, 64-hex seed, or base64 32-byte seed",
      );
    }
    const pkcs8Der = Buffer.concat([
      Buffer.from("302e020100300506032b657004220420", "hex"),
      seed,
    ]);
    keyObj = createPrivateKey({ key: pkcs8Der, format: "der", type: "pkcs8" });
  }
  if (keyObj.asymmetricKeyType !== "ed25519") {
    throw new Error(
      `Expected ed25519 signing key, got ${keyObj.asymmetricKeyType}`,
    );
  }
  return keyObj;
}

/** Signs raw manifest bytes with Ed25519 and returns base64 + newline for .sig files. */
export function signManifestBytes(
  manifestBytes,
  privateKeyInput,
  publicKeyHex,
) {
  const privKey = loadEd25519PrivateKey(privateKeyInput);
  const pubKey = createPublicKey(privKey);
  const raw = Buffer.from(pubKey.export({ format: "jwk" }).x, "base64url");
  if (
    !/^[a-f0-9]{64}$/i.test(publicKeyHex ?? "") ||
    raw.toString("hex") !== publicKeyHex.toLowerCase()
  )
    throw new Error(
      "Manifest signing identity does not match the pinned public key",
    );
  const sig = cryptoSign(null, manifestBytes, privKey);
  if (!cryptoVerify(null, manifestBytes, pubKey, sig)) {
    throw new Error("Ed25519 self-verification failed for manifest signature");
  }
  return sig.toString("base64") + "\n";
}

function inspectFile(filePath) {
  const bytes = readFileSync(filePath);
  return { sha256: sha256Hex(bytes), bytes: bytes.length };
}

function inferArchFromNames(filename, metaFiles = {}, fallback = "amd64") {
  const lower = filename.toLowerCase();
  if (lower.includes("arm64") || lower.includes("aarch64")) return "arm64";
  if (
    lower.includes("amd64") ||
    lower.includes("x86_64") ||
    lower.includes("x64")
  ) {
    return "amd64";
  }
  for (const name of Object.keys(metaFiles)) {
    const m =
      /^fased-app-(?:linux|darwin|windows)-(amd64|arm64)\.(?:zip|tar\.gz)$/.exec(
        name,
      );
    if (m) return m[1];
  }
  return fallback;
}

function classifyDesktopFile(filename, platform, metaFiles) {
  if (
    /\.AppImage$/i.test(filename) ||
    /\.deb$/i.test(filename) ||
    /\.rpm$/i.test(filename)
  ) {
    return {
      outputName: filename,
      os: "linux",
      arch: inferArchFromNames(filename, metaFiles, "amd64"),
      kind: "desktop",
    };
  }
  if (/^fased-app-macos.*\.dmg$/i.test(filename)) {
    return {
      outputName: filename,
      os: "darwin",
      arch: inferArchFromNames(filename, metaFiles, "arm64"),
      kind: "desktop",
    };
  }
  if (/^fased-app-windows-setup.*\.exe$/i.test(filename)) {
    return {
      outputName: filename,
      os: "windows",
      arch: inferArchFromNames(filename, metaFiles, "amd64"),
      kind: "desktop",
    };
  }
  const portable =
    /^fased-app-(linux|darwin|windows)-(amd64|arm64)\.(tar\.gz|zip)$/.exec(
      filename,
    );
  if (portable) {
    const [, os, arch, ext] = portable;
    return {
      outputName: `fased-desktop-${os}-${arch}.${ext}`,
      os,
      arch,
      kind: "desktop",
    };
  }
  if (platform) {
    return null;
  }
  return null;
}

function collectDesktopDirs(desktopRoot, explicitDirs = []) {
  const dirs = [];
  for (const d of explicitDirs) {
    if (d && existsSync(d)) dirs.push(path.resolve(d));
  }
  if (desktopRoot && existsSync(desktopRoot)) {
    const directMeta = path.join(desktopRoot, "native-package-result.json");
    if (existsSync(directMeta)) {
      dirs.push(path.resolve(desktopRoot));
    } else {
      for (const entry of readdirSync(desktopRoot).sort()) {
        const full = path.join(desktopRoot, entry);
        if (
          statSync(full).isDirectory() &&
          existsSync(path.join(full, "native-package-result.json"))
        ) {
          dirs.push(path.resolve(full));
        }
      }
    }
  }
  return dirs;
}

/**
 * Merges headless CLI archives + rendered install scripts + 3-OS native desktop
 * installers into one verified release directory with a unified
 * desktop-release-manifest.json and SHA256SUMS.txt.
 */
export function assembleDualTrackRelease({
  cliDir,
  desktopRoot = "",
  desktopDirs = [],
  outDir,
  signingKey = "",
  signingKeyFile = "",
  requireSig = false,
  expiresAt = 0,
  requireSigned = false,
  linuxOnly = false,
  expectedSource = "",
  publicKeyHex = "",
  provenanceVerified = false,
  rpmPrivateKey = "",
  rpmFingerprint = "",
}) {
  if (linuxOnly && !requireSigned)
    throw Error("Linux x64 requires signed assembly");
  if (!cliDir || !existsSync(cliDir)) {
    throw new Error(`CLI archive directory not found: ${cliDir}`);
  }
  if (!outDir) {
    throw new Error("Output directory is required");
  }

  const cliManifestPath = path.join(cliDir, "desktop-release-manifest.json");
  if (!existsSync(cliManifestPath)) {
    throw new Error(`Missing CLI manifest: ${cliManifestPath}`);
  }
  const cliManifest = JSON.parse(readFileSync(cliManifestPath, "utf8"));
  const { version, releaseTag, source } = cliManifest;
  if (!version || !releaseTag || !source) {
    throw new Error("CLI manifest is missing version, releaseTag, or source");
  }

  if (expectedSource && source !== expectedSource)
    throw new Error("Source commit mismatch against workflow revision");
  if (releaseTag !== `v${version}`)
    throw new Error("Canonical release tag required");
  const inventory = new Map([
    ["install.sh", ["all", "all", "installer"]],
    ["install.ps1", ["windows", "all", "installer"]],
  ]);
  for (const { os, arch } of CLI_TARGETS) {
    const extensions =
      os === "darwin"
        ? ["zip", "tar.gz"]
        : [os === "windows" ? "zip" : "tar.gz"];
    for (const ext of extensions)
      inventory.set(`fased-app-${os}-${arch}.${ext}`, [os, arch, "cli"]);
  }
  for (const [name, [os, arch, kind]] of inventory) {
    const asset = cliManifest.assets?.[name];
    if (!asset) throw new Error(`Missing CLI target: ${name}`);
    if (
      asset.os !== os ||
      asset.arch !== arch ||
      asset.kind !== kind ||
      !(asset.bytes > 0)
    )
      throw new Error(`CLI target mismatch: ${name}`);
  }
  if (Object.keys(cliManifest.assets).length !== inventory.size)
    throw new Error("Unexpected CLI asset");
  rmSync(outDir, { recursive: true, force: true });
  mkdirSync(outDir, { recursive: true, mode: 0o755 });

  const assets = {};

  // 1. Copy and re-verify all CLI track assets (preserving exact SHA-256 pins in install.sh & install.ps1).
  for (const [name, meta] of Object.entries(cliManifest.assets || {})) {
    if (path.basename(name) !== name) {
      throw new Error(`Unsafe CLI asset name: ${name}`);
    }
    if (
      linuxOnly &&
      !["install.sh", "fased-app-linux-amd64.tar.gz"].includes(name)
    )
      continue;
    const src = path.join(cliDir, name);
    if (!existsSync(src)) {
      throw new Error(`Missing CLI asset referenced by manifest: ${name}`);
    }
    const dst = path.join(outDir, name);
    copyFileSync(src, dst);
    const actual = inspectFile(dst);
    if (actual.sha256 !== meta.sha256 || actual.bytes !== meta.bytes) {
      throw new Error(`CLI asset integrity mismatch for ${name}`);
    }
    assets[name] = {
      sha256: actual.sha256,
      bytes: actual.bytes,
      os: meta.os,
      arch: meta.arch,
      kind: meta.kind,
    };
  }

  // 2. Merge native desktop packages from each OS artifact directory.
  const resolvedDesktopDirs = collectDesktopDirs(desktopRoot, desktopDirs);
  const platformSigning = new Map();

  for (const dir of resolvedDesktopDirs) {
    const metaPath = path.join(dir, "native-package-result.json");
    const meta = JSON.parse(readFileSync(metaPath, "utf8"));
    if (linuxOnly && meta.platform !== "linux") continue;
    if (meta.source !== source) {
      throw new Error(
        `Source commit mismatch in ${metaPath}: expected ${source}, got ${meta.source}`,
      );
    }
    if (meta.version !== version)
      throw new Error(`Native version mismatch: ${metaPath}`);
    if (
      !["linux", "darwin", "win32"].includes(meta.platform) ||
      (meta.platform !== "linux" && platformSigning.has(meta.platform))
    )
      throw new Error("Unexpected or duplicate desktop platform");
    platformSigning.set(meta.platform, {
      signed: meta.signed === true,
      notarized: meta.notarized === true,
    });

    const packagesDir = existsSync(path.join(dir, "packages"))
      ? path.join(dir, "packages")
      : dir;

    for (const [filename, expected] of Object.entries(meta.files || {})) {
      if (path.basename(filename) !== filename) {
        throw new Error(`Unsafe desktop artifact filename: ${filename}`);
      }
      const classified = classifyDesktopFile(
        filename,
        meta.platform,
        meta.files,
      );
      if (!classified || (linuxOnly && classified.arch !== "amd64")) continue;
      if (
        classified.os !==
          (meta.platform === "win32" ? "windows" : meta.platform) ||
        !(expected.bytes > 0)
      )
        throw new Error(`Desktop target mismatch: ${filename}`);

      if (filename.endsWith(".AppImage")) {
        const pin = appImageRuntimes[classified.arch];
        const input = meta.linuxPackages?.runtime;
        if (!pin || input?.asset !== pin.asset || input?.sha256 !== pin.sha256)
          throw Error("Unverified AppImage runtime for " + filename);
      }
      const src = path.join(packagesDir, filename);
      if (!existsSync(src)) {
        throw new Error(
          `Missing desktop artifact ${filename} in ${packagesDir}`,
        );
      }
      if (classified.outputName in assets) {
        throw new Error(
          `Duplicate assembled release asset: ${classified.outputName}`,
        );
      }
      const dst = path.join(outDir, classified.outputName);
      copyFileSync(src, dst);
      const actual = inspectFile(dst);
      if (
        actual.sha256 !== expected.sha256 ||
        actual.bytes !== expected.bytes
      ) {
        throw new Error(
          `Desktop artifact integrity mismatch for ${filename} (${dir})`,
        );
      }
      assets[classified.outputName] = {
        sha256: actual.sha256,
        bytes: actual.bytes,
        os: classified.os,
        arch: classified.arch,
        kind: classified.kind,
      };
    }
  }

  const darwinSign = platformSigning.get("darwin");
  const winSign = platformSigning.get("win32");
  const nativeReady = Boolean(
    darwinSign?.signed && darwinSign?.notarized && winSign?.signed,
  );

  for (const [os, arch, extensions] of [
    ["linux", "amd64", [".deb", ".rpm", ".AppImage"]],
    ["linux", "arm64", [".deb", ".rpm", ".AppImage"]],
    ["darwin", "arm64", [".dmg"]],
    ["windows", "amd64", [".exe"]],
  ]) {
    if (linuxOnly && (os !== "linux" || arch !== "amd64")) continue;
    for (const ext of extensions) {
      const matches = Object.entries(assets).filter(
        ([name, a]) =>
          a.kind === "desktop" &&
          a.os === os &&
          a.arch === arch &&
          name.endsWith(ext),
      );
      if (matches.length !== 1)
        throw new Error(`Missing or duplicate ${os} ${arch} ${ext} installer`);
    }
  }
  if (
    nativeReady &&
    (!assets["fased-app-macos.dmg"] || !assets["fased-app-windows-setup.exe"])
  )
    throw new Error("Inconsistent native signing metadata");
  if (requireSigned && !linuxOnly && !nativeReady)
    throw new Error("Verified native signing and notarization required");
  if (requireSigned && !/^[a-f0-9]{40}$/.test(expectedSource))
    throw new Error("Verified source commit required for signed assembly");
  if (requireSigned && provenanceVerified !== true)
    throw new Error("Verified build provenance required for signed assembly");
  let rawSigningKey = String(signingKey || "").trim();
  if (!rawSigningKey && signingKeyFile) {
    rawSigningKey = readFileSync(path.resolve(signingKeyFile), "utf8").trim();
  }
  if (!rawSigningKey && process.env.FASED_MANIFEST_ED25519_PRIVATE_KEY) {
    rawSigningKey = process.env.FASED_MANIFEST_ED25519_PRIVATE_KEY.trim();
  }
  const mustSign = Boolean(
    requireSigned ||
    requireSig ||
    process.env.FASED_REQUIRE_MANIFEST_SIG === "1",
  );
  if (mustSign && !rawSigningKey) {
    throw new Error(
      "Manifest signature required (--require-sig / FASED_REQUIRE_MANIFEST_SIG=1) but no Ed25519 signing key provided",
    );
  }
  const issuedAt = Math.floor(Date.now() / 1000);
  if (
    rawSigningKey &&
    (!Number.isSafeInteger(expiresAt) || expiresAt <= issuedAt)
  )
    throw new Error(
      "Signed manifest requires a future FASED_MANIFEST_EXPIRES_AT in Unix seconds",
    );
  let rpmSigner = null;
  if (requireSigned) {
    const rpms = Object.keys(assets).filter((name) => name.endsWith(".rpm"));
    const certificate = "fased-rpm-signing-key.asc";
    rpmSigner = signReleaseRpms(
      rpms.map((name) => ({
        file: path.join(outDir, name),
        version: rpmVersion(version),
        arch: rpmArch(assets[name].arch),
      })),
      outDir,
      rpmPrivateKey,
      rpmFingerprint,
    );
    assets[certificate] = {
      ...inspectFile(path.join(outDir, certificate)),
      os: "linux",
      arch: "all",
      kind: "signing-key",
    };
    for (const name of rpms) {
      const { sha256, bytes } = inspectFile(path.join(outDir, name));
      Object.assign(assets[name], { sha256, bytes });
    }
  }
  if (rawSigningKey)
    writeCLIInstallers(
      outDir,
      assets,
      { version, issuedAt, expiresAt },
      linuxOnly ? [{ os: "linux", arch: "amd64" }] : CLI_TARGETS,
    );
  const signed = (linuxOnly || nativeReady) && Boolean(rpmSigner);
  // 3. Emit unified desktop-release-manifest.json and SHA256SUMS.txt.
  const sortedAssets = {};
  for (const key of Object.keys(assets).sort()) {
    sortedAssets[key] = assets[key];
  }
  const unifiedManifest = buildDesktopReleaseManifest({
    version,
    releaseTag,
    source,
    signed,
    assets: sortedAssets,
  });
  unifiedManifest.signingByPlatform = {
    darwin: {
      signed: Boolean(darwinSign?.signed),
      notarized: Boolean(darwinSign?.notarized),
    },
    windows: {
      signed: Boolean(winSign?.signed),
    },
    linux: {
      signed: false,
      attested: provenanceVerified === true,
      ...(rpmSigner ? { rpmSigner } : {}),
    },
  };
  if (rawSigningKey) Object.assign(unifiedManifest, { issuedAt, expiresAt });
  const manifestBytes = Buffer.from(
    JSON.stringify(unifiedManifest, null, 2) + "\n",
  );
  const sigText = rawSigningKey
    ? signManifestBytes(manifestBytes, rawSigningKey, publicKeyHex)
    : "";
  const manifestSigned = Boolean(sigText);
  writeFileSync(
    path.join(outDir, "desktop-release-manifest.json"),
    manifestBytes,
    { mode: 0o644 },
  );

  if (manifestSigned) {
    writeFileSync(
      path.join(outDir, "desktop-release-manifest.json.sig"),
      sigText,
      {
        mode: 0o644,
      },
    );
  }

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

  const verification = verifyChecksumsAndManifest(outDir);
  return {
    version,
    releaseTag,
    source,
    signed,
    manifestSigned,
    assetCount: Object.keys(sortedAssets).length,
    desktopPlatforms: [...platformSigning.keys()].sort(),
    verification,
  };
}

function parseArgs(argv) {
  const opts = {
    cliDir: ".evidence/dual-track-cli",
    desktopRoot: ".evidence/desktop-artifacts",
    desktopDirs: [],
    outDir: ".evidence/dual-track-release",
    signingKeyFile: "",
    linuxOnly: process.env.FASED_LINUX_X64_ONLY === "true",
    rpmPrivateKey: process.env.FASED_RPM_PRIVATE_KEY,
    rpmFingerprint: process.env.FASED_RPM_FINGERPRINT,
    requireSig: false,
    expiresAt: Number(process.env.FASED_MANIFEST_EXPIRES_AT || 0),
    publicKeyHex: (process.env.FASED_MANIFEST_PUBKEY_HEX || "").trim(),
    expectedSource: process.env.GITHUB_SHA || "",
    requireSigned:
      process.env.FASED_REQUIRE_SIGNED === "true" ||
      process.env.FASED_REQUIRE_SIGNED === "1",
    provenanceVerified: process.env.FASED_PROVENANCE_VERIFIED === "true",
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--cli-dir" && i + 1 < argv.length) {
      opts.cliDir = argv[++i];
    } else if (arg === "--desktop-root" && i + 1 < argv.length) {
      opts.desktopRoot = argv[++i];
    } else if (arg === "--desktop-dir" && i + 1 < argv.length) {
      opts.desktopDirs.push(argv[++i]);
    } else if (arg === "--out-dir" && i + 1 < argv.length) {
      opts.outDir = argv[++i];
    } else if (arg === "--signing-key-file" && i + 1 < argv.length) {
      opts.signingKeyFile = argv[++i];
    } else if (arg === "--require-sig") {
      opts.requireSig = true;
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  return opts;
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  const summary = assembleDualTrackRelease(parseArgs(process.argv.slice(2)));
  console.log(JSON.stringify(summary, null, 2));
}
