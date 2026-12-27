import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import {
  createHash,
  generateKeyPairSync,
  sign as cryptoSign,
} from "node:crypto";
import { gzipSync } from "node:zlib";
import {
  chmodSync,
  constants as fsConstants,
  accessSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  statSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import https from "node:https";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { pathToFileURL } from "node:url";
import {
  renderDualTrackCliEntry,
  renderWindowsEntry,
} from "./render-install-entry.mjs";
import {
  buildWindowsSigntoolVerifyArgs,
  findWindowsSigntool,
} from "./signing-helpers.mjs";
import { cleanupUbuntuPreparation } from "./ubuntu-preparation.mjs";

function sha256Hex(buf) {
  return createHash("sha256").update(buf).digest("hex");
}

function hostOsArch(platform = process.platform, arch = process.arch) {
  const mappedOS =
    platform === "win32"
      ? "windows"
      : platform === "darwin" || platform === "linux"
        ? platform
        : null;
  const mappedArch =
    arch === "x64" || arch === "amd64"
      ? "amd64"
      : arch === "arm64"
        ? "arm64"
        : null;
  if (!mappedOS || !mappedArch) {
    throw new Error(`Unsupported host platform: ${platform}/${arch}`);
  }
  return { os: mappedOS, arch: mappedArch };
}

/** Verifies every entry in SHA256SUMS.txt and desktop-release-manifest.json against files in cliDir. */
export function verifyChecksumsAndManifest(cliDir, requiredArchive) {
  const sumsPath = path.join(cliDir, "SHA256SUMS.txt");
  const manifestPath = path.join(cliDir, "desktop-release-manifest.json");
  const sumsRaw = readFileSync(sumsPath, "utf8");
  const lines = sumsRaw
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter(Boolean);
  assert.ok(lines.length > 0, "SHA256SUMS.txt must not be empty");

  const actualDigests = new Map();
  for (const line of lines) {
    const m = /^([a-f0-9]{64})\s+(.+)$/.exec(line);
    assert.ok(m, `Malformed SHA256SUMS line: ${line}`);
    const [, expectedDigest, filename] = m;
    assert.equal(path.basename(filename), filename, `Unsafe name: ${filename}`);
    assert.ok(
      !actualDigests.has(filename),
      `Duplicate checksum inventory entry: ${filename}`,
    );
    const filePath = path.join(cliDir, filename);
    const bytes = readFileSync(filePath);
    const gotDigest = sha256Hex(bytes);
    assert.equal(
      gotDigest,
      expectedDigest,
      `SHA-256 mismatch for ${filename}: got ${gotDigest}, expected ${expectedDigest}`,
    );
    actualDigests.set(filename, { sha256: gotDigest, bytes: bytes.length });
  }

  const manifest = JSON.parse(readFileSync(manifestPath, "utf8"));
  assert.equal(manifest.schemaVersion, 1);
  const assets = manifest.assets || {};
  assert.ok(
    Object.keys(assets).length > 0,
    "Manifest assets must not be empty",
  );
  const expected = Object.keys(assets);
  const manifestName = path.basename(manifestPath);
  const signatureName = manifestName + ".sig";
  if (existsSync(manifestPath + ".sig")) expected.push(signatureName);
  expected.push(manifestName);
  assert.deepEqual(
    [...actualDigests.keys()].sort(),
    expected.sort(),
    "Checksum inventory does not match manifest",
  );
  if (requiredArchive) {
    assert.equal(
      assets[requiredArchive]?.kind,
      "cli",
      `Missing CLI archive: ${requiredArchive}`,
    );
  }
  for (const [name, meta] of Object.entries(assets)) {
    const actual = actualDigests.get(name);
    assert.equal(
      actual.sha256,
      meta.sha256,
      `Manifest sha256 mismatch for ${name}`,
    );
    assert.equal(
      actual.bytes,
      meta.bytes,
      `Manifest byte size mismatch for ${name}`,
    );
  }

  return {
    source: manifest.source,
    version: manifest.version,
    releaseTag: manifest.releaseTag,
    verifiedSumsCount: actualDigests.size,
    verifiedManifestCount: Object.keys(assets).length,
  };
}

export function resolveOpenSSLBinary(platform = process.platform) {
  if (platform === "win32") {
    for (const candidate of [
      "openssl",
      "C:\\Program Files\\Git\\usr\\bin\\openssl.exe",
      "C:\\Program Files\\Git\\mingw64\\bin\\openssl.exe",
    ]) {
      const probe = spawnSync(candidate, ["version"], {
        encoding: "utf8",
        timeout: 10000,
      });
      if (probe.status === 0) return candidate;
    }
    throw new Error("Unable to locate openssl executable on Windows host");
  }
  return "openssl";
}

/** Generates a disposable self-signed TLS CA/leaf certificate valid for 127.0.0.1. */
export function createLoopbackFixtureTLS(workDir, platform = process.platform) {
  const opensslBin = resolveOpenSSLBinary(platform);
  const cnfPath = path.join(workDir, "openssl-loopback.cnf");
  const keyPath = path.join(workDir, "loopback.key");
  const certPath = path.join(workDir, "loopback.crt");

  writeFileSync(
    cnfPath,
    [
      "[req]",
      "prompt = no",
      "distinguished_name = dn",
      "x509_extensions = v3_ca",
      "",
      "[dn]",
      "CN = fased-smoke.invalid",
      "",
      "[v3_ca]",
      "subjectKeyIdentifier = hash",
      "authorityKeyIdentifier = keyid:always,issuer",
      "basicConstraints = critical, CA:TRUE",
      "keyUsage = critical, digitalSignature, keyCertSign, keyEncipherment",
      "extendedKeyUsage = serverAuth",
      "subjectAltName = IP:127.0.0.1",
      "",
    ].join("\n"),
    { mode: 0o600 },
  );

  execFileSync(
    opensslBin,
    [
      "req",
      "-x509",
      "-newkey",
      "rsa:2048",
      "-nodes",
      "-days",
      "2",
      "-keyout",
      keyPath,
      "-out",
      certPath,
      "-config",
      cnfPath,
      "-extensions",
      "v3_ca",
    ],
    { encoding: "utf8", timeout: 20000 },
  );

  return {
    keyPath,
    certPath,
    keyPem: readFileSync(keyPath),
    certPem: readFileSync(certPath),
  };
}

function crc32(buf) {
  let crc = 0xffffffff;
  for (let i = 0; i < buf.length; i += 1) {
    crc ^= buf[i];
    for (let bit = 0; bit < 8; bit += 1) {
      crc = (crc & 1) !== 0 ? (crc >>> 1) ^ 0xedb88320 : crc >>> 1;
    }
  }
  return (crc ^ 0xffffffff) >>> 0;
}

/** Builds a minimal POSIX ustar .tar.gz archive containing one regular file. */
export function buildSingleFileTarGz(entryPath, contentBytes, mode = 0o755) {
  const cleanName = String(entryPath || "")
    .replaceAll("\\", "/")
    .replace(/^\/+/, "");
  const raw = Buffer.isBuffer(contentBytes)
    ? contentBytes
    : Buffer.from(contentBytes);
  assert.ok(cleanName.length > 0 && cleanName.length <= 256);

  let nameField = cleanName;
  let prefixField = "";
  if (Buffer.byteLength(cleanName, "utf8") > 100) {
    const slashIdx = cleanName.lastIndexOf("/");
    assert.ok(slashIdx > 0, `Tar entry path exceeds 100 bytes: ${cleanName}`);
    prefixField = cleanName.slice(0, slashIdx);
    nameField = cleanName.slice(slashIdx + 1);
    assert.ok(Buffer.byteLength(prefixField, "utf8") <= 155);
    assert.ok(Buffer.byteLength(nameField, "utf8") <= 100);
  }

  const header = Buffer.alloc(512, 0);
  const writeOctal = (offset, length, value) => {
    const oct = value.toString(8).padStart(length - 1, "0");
    header.write(oct.slice(-(length - 1)) + "\0", offset, length, "ascii");
  };
  header.write(nameField, 0, 100, "utf8");
  writeOctal(100, 8, mode & 0o7777);
  writeOctal(108, 8, 0);
  writeOctal(116, 8, 0);
  writeOctal(124, 12, raw.length);
  writeOctal(136, 12, Math.floor(Date.now() / 1000));
  header.fill(0x20, 148, 156);
  header.write("0", 156, 1, "ascii");
  header.write("ustar\0", 257, 6, "ascii");
  header.write("00", 263, 2, "ascii");
  if (prefixField) {
    header.write(prefixField, 345, 155, "utf8");
  }
  let sum = 0;
  for (let i = 0; i < 512; i += 1) sum += header[i];
  header.write(sum.toString(8).padStart(6, "0") + "\0 ", 148, 8, "ascii");

  const rem = raw.length % 512;
  const pad = rem === 0 ? Buffer.alloc(0) : Buffer.alloc(512 - rem, 0);
  const trailer = Buffer.alloc(1024, 0);
  return gzipSync(Buffer.concat([header, raw, pad, trailer]));
}

/** Builds a minimal uncompressed (STORE) .zip archive containing one regular file. */
export function buildSingleFileZip(entryPath, contentBytes) {
  const cleanName = String(entryPath || "")
    .replaceAll("\\", "/")
    .replace(/^\/+/, "");
  const nameBuf = Buffer.from(cleanName, "utf8");
  const raw = Buffer.isBuffer(contentBytes)
    ? contentBytes
    : Buffer.from(contentBytes);
  const checksum = crc32(raw);

  const localHeader = Buffer.alloc(30 + nameBuf.length);
  localHeader.writeUInt32LE(0x04034b50, 0);
  localHeader.writeUInt16LE(20, 4);
  localHeader.writeUInt16LE(0, 6);
  localHeader.writeUInt16LE(0, 8);
  localHeader.writeUInt16LE(0, 10);
  localHeader.writeUInt16LE(0x5421, 12);
  localHeader.writeUInt32LE(checksum, 14);
  localHeader.writeUInt32LE(raw.length, 18);
  localHeader.writeUInt32LE(raw.length, 22);
  localHeader.writeUInt16LE(nameBuf.length, 26);
  localHeader.writeUInt16LE(0, 28);
  nameBuf.copy(localHeader, 30);

  const centralOffset = localHeader.length + raw.length;
  const centralHeader = Buffer.alloc(46 + nameBuf.length);
  centralHeader.writeUInt32LE(0x02014b50, 0);
  centralHeader.writeUInt16LE((3 << 8) | 20, 4);
  centralHeader.writeUInt16LE(20, 6);
  centralHeader.writeUInt16LE(0, 8);
  centralHeader.writeUInt16LE(0, 10);
  centralHeader.writeUInt16LE(0, 12);
  centralHeader.writeUInt16LE(0x5421, 14);
  centralHeader.writeUInt32LE(checksum, 16);
  centralHeader.writeUInt32LE(raw.length, 20);
  centralHeader.writeUInt32LE(raw.length, 24);
  centralHeader.writeUInt16LE(nameBuf.length, 28);
  centralHeader.writeUInt16LE(0, 30);
  centralHeader.writeUInt16LE(0, 32);
  centralHeader.writeUInt16LE(0, 34);
  centralHeader.writeUInt16LE(0, 36);
  centralHeader.writeUInt32LE((0o100755 << 16) >>> 0, 38);
  centralHeader.writeUInt32LE(0, 42);
  nameBuf.copy(centralHeader, 46);

  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(0, 4);
  eocd.writeUInt16LE(0, 6);
  eocd.writeUInt16LE(1, 8);
  eocd.writeUInt16LE(1, 10);
  eocd.writeUInt32LE(centralHeader.length, 12);
  eocd.writeUInt32LE(centralOffset, 16);
  eocd.writeUInt16LE(0, 20);

  return Buffer.concat([localHeader, raw, centralHeader, eocd]);
}

/** Creates a disposable Ed25519 signing keypair and 64-char hex public key. */
export function createEphemeralEd25519Keypair() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const spkiDer = publicKey.export({ type: "spki", format: "der" });
  const rawPubKey = spkiDer.subarray(-32);
  assert.equal(rawPubKey.length, 32);
  return {
    privateKey,
    publicKey,
    publicKeyHex: rawPubKey.toString("hex"),
  };
}

/** Builds signed desktop-release-manifest.json, .sig, and SHA256SUMS.txt bytes for loopback upgrade smoke. */
export function buildSignedUpdateReleaseFixture({
  version,
  targetOS,
  targetArch,
  archiveName,
  archiveBytes,
  privateKey,
  issuedAt = Math.floor(Date.now() / 1000),
}) {
  const archiveBuf = Buffer.isBuffer(archiveBytes)
    ? archiveBytes
    : Buffer.from(archiveBytes);
  const archiveSha256 = sha256Hex(archiveBuf);
  const sumsBytes = Buffer.from(`${archiveSha256}  ${archiveName}\n`, "utf8");
  const sumsSha256 = sha256Hex(sumsBytes);
  const releaseTag = `v${version}`;
  const manifest = {
    schemaVersion: 1,
    issuedAt,
    expiresAt: issuedAt + 3600,
    version,
    releaseTag,
    source: "a".repeat(40),
    signed: true,
    assets: {
      [archiveName]: {
        url: `https://github.com/fased-ai/fased-app/releases/download/${releaseTag}/${archiveName}`,
        sha256: archiveSha256,
        bytes: archiveBuf.length,
        os: targetOS,
        arch: targetArch,
        kind: "cli",
      },
      "SHA256SUMS.txt": {
        url: `https://github.com/fased-ai/fased-app/releases/download/${releaseTag}/SHA256SUMS.txt`,
        sha256: sumsSha256,
        bytes: sumsBytes.length,
        os: "all",
        arch: "all",
        kind: "checksums",
      },
    },
  };
  const manifestBytes = Buffer.from(
    JSON.stringify(manifest, null, 2) + "\n",
    "utf8",
  );
  const sigBytes = Buffer.from(
    cryptoSign(null, manifestBytes, privateKey).toString("base64") + "\n",
    "utf8",
  );
  return {
    manifestBytes,
    sigBytes,
    sumsBytes,
    archiveBytes: archiveBuf,
    archiveSha256,
  };
}

/** Serves exact, tampered, and optional extra/update routes over loopback HTTPS for installer verification. */
export async function startLoopbackArchiveServer({
  keyPem,
  certPem,
  archiveName,
  archiveBytes,
  extraRoutes = {},
}) {
  const tamperedBytes = Buffer.from(archiveBytes);
  tamperedBytes[tamperedBytes.length - 1] ^= 0xff;
  const requests = [];
  const routes = new Map();

  const setRoute = (
    urlPath,
    body,
    contentType = "application/octet-stream",
  ) => {
    const normalized = urlPath.startsWith("/") ? urlPath : `/${urlPath}`;
    const buf = Buffer.isBuffer(body) ? body : Buffer.from(body);
    routes.set(normalized, { body: buf, contentType });
  };

  setRoute(`/${archiveName}`, archiveBytes, "application/octet-stream");
  setRoute(
    `/tampered/${archiveName}`,
    tamperedBytes,
    "application/octet-stream",
  );
  for (const [routePath, spec] of Object.entries(extraRoutes || {})) {
    if (Buffer.isBuffer(spec) || typeof spec === "string") {
      setRoute(routePath, spec);
    } else if (spec && spec.body !== undefined) {
      setRoute(
        routePath,
        spec.body,
        spec.contentType || "application/octet-stream",
      );
    }
  }

  const server = https.createServer(
    { key: keyPem, cert: certPem },
    (req, res) => {
      const urlPath = (req.url || "/").split("?")[0];
      requests.push(urlPath);
      res.setHeader("Connection", "close");
      const entry = routes.get(urlPath);
      if (entry) {
        res.writeHead(200, {
          "Content-Type": entry.contentType,
          "Content-Length": entry.body.length,
        });
        res.end(entry.body);
        return;
      }
      res.writeHead(404);
      res.end("not found");
    },
  );

  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });

  const addr = server.address();
  const port = typeof addr === "object" && addr ? addr.port : 0;
  return {
    port,
    requests,
    setRoute,
    close: async () => {
      server.closeAllConnections?.();
      await new Promise((resolve) => server.close(() => resolve()));
    },
  };
}

async function findFreeLoopbackPort() {
  const probe = net.createServer();
  await new Promise((resolve, reject) => {
    probe.once("error", reject);
    probe.listen(0, "127.0.0.1", resolve);
  });
  const addr = probe.address();
  const port = typeof addr === "object" && addr ? addr.port : 0;
  await new Promise((resolve) => probe.close(resolve));
  return port;
}

async function pollHealthOk(port, timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs;
  const url = `http://127.0.0.1:${port}/api/v1/health`;
  let lastErr = "no response";
  while (Date.now() < deadline) {
    try {
      const resp = await fetch(url, {
        signal: AbortSignal.timeout(2000),
        headers: { Connection: "close" },
      });
      if (resp.status === 200) {
        return await resp.text();
      }
      lastErr = `HTTP ${resp.status}`;
    } catch (err) {
      lastErr = err instanceof Error ? err.message : String(err);
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`Timed out waiting for ${url}: ${lastErr}`);
}

// Limit smoke execution to the exact host artifacts from the paired build.
export function verifyNativeInventory(
  dir,
  files,
  meta,
  manifest,
  platform,
  arch,
) {
  assert.ok(meta, "Missing native-package-result.json");
  assert.equal(meta.platform, platform, "Desktop platform mismatch");
  for (const key of ["version", "source"]) {
    assert.ok(
      manifest[key] && meta[key] === manifest[key],
      "Desktop " + key + " mismatch",
    );
  }
  const suffix = meta.signed ? "" : "-unsigned";
  const required = {
    linux: ["deb", "rpm", "AppImage"].map(
      (ext) => `fased-app-linux-${arch}.${ext}`,
    ),
    darwin: [`fased-app-macos${suffix}.dmg`],
    win32: [
      `fased-app-windows-setup${suffix}.exe`,
      `fased-app-windows-${arch}.zip`,
    ],
  }[platform];
  for (const name of required) {
    assert.ok(files.includes(name), "Missing desktop package " + name);
    const entry = meta.files?.[name];
    assert.ok(entry, "Unlisted desktop package " + name);
    const bytes = readFileSync(path.join(dir, name));
    assert.equal(bytes.length, entry.bytes, "Size mismatch for " + name);
    assert.equal(sha256Hex(bytes), entry.sha256, "Digest mismatch for " + name);
  }
  return required;
}

function verifyDesktopVersions(engineBin, desktopBin, expected) {
  const opts = { encoding: "utf8", timeout: 10000 };
  const version = JSON.parse(
    execFileSync(engineBin, ["version", "--json"], opts),
  ).version;
  assert.ok(version, "Empty engine version");
  if (expected) assert.equal(version, expected, "Engine version mismatch");
  assert.equal(
    execFileSync(desktopBin, ["--version"], opts).trim(),
    version,
    "Desktop version mismatch",
  );
}

export function verifyDesktopPackages({
  packagesDir,
  workDir,
  cliDir,
  arch,
  requiredManifest,
}) {
  const out = {
    checked: [],
    cliOnly: true,
    signed: false,
    notarized: false,
    desktopBinaryVerified: false,
  };
  if (!packagesDir || !existsSync(packagesDir)) {
    assert.ok(!requiredManifest, "Missing desktop packages directory");
    return out;
  }
  let files = readdirSync(packagesDir);
  const nativeResultPath = path.join(packagesDir, "native-package-result.json");
  const rootNativeResult = path.resolve(
    packagesDir,
    "../native-package-result.json",
  );
  const nativeMeta = existsSync(nativeResultPath)
    ? JSON.parse(readFileSync(nativeResultPath, "utf8"))
    : existsSync(rootNativeResult)
      ? JSON.parse(readFileSync(rootNativeResult, "utf8"))
      : null;
  if (requiredManifest)
    files = verifyNativeInventory(
      packagesDir,
      files,
      nativeMeta,
      requiredManifest,
      process.platform,
      arch,
    );
  if (nativeMeta) {
    out.signed = Boolean(nativeMeta.signed);
    out.notarized = Boolean(nativeMeta.notarized);
  }

  const matchesLinuxArch = (name) => {
    if (!arch) return true;
    if (arch === "amd64")
      return !name.includes("arm64") && !name.includes("aarch64");
    return (
      name.includes(arch) || (arch === "arm64" && name.includes("aarch64"))
    );
  };

  if (process.platform === "linux") {
    const debName = files.find(
      (f) => f.endsWith(".deb") && matchesLinuxArch(f),
    );
    if (debName) {
      const debPath = path.join(packagesDir, debName);
      const depends = execFileSync("dpkg-deb", ["-f", debPath, "Depends"], {
        encoding: "utf8",
        timeout: 20000,
      });
      assert.match(depends, /(?:^|,\s*)libwebkit2gtk-4\.1-0(?:,|$)/m);
      const listing = execFileSync("dpkg-deb", ["-c", debPath], {
        encoding: "utf8",
        timeout: 20000,
      });
      assert.match(listing, /\.\/opt\/fased-app\/fased-app/);
      assert.match(listing, /\.\/opt\/fased-app\/fased-desktop/);
      assert.match(
        listing,
        /\.\/usr\/bin\/fased-app -> \/opt\/fased-app\/fased-app/,
      );
      assert.match(
        listing,
        /\.\/usr\/bin\/fased-desktop -> \/opt\/fased-app\/fased-desktop/,
      );
      out.checked.push(debName);
    }
    const rpmName = files.find(
      (f) => f.endsWith(".rpm") && matchesLinuxArch(f),
    );
    if (rpmName) {
      const rpmPath = path.join(packagesDir, rpmName);
      const listing = execFileSync("rpm", ["-qpl", rpmPath], {
        encoding: "utf8",
        timeout: 20000,
      });
      assert.match(listing, /^\/opt\/fased-app\/fased-app$/m);
      assert.match(listing, /^\/opt\/fased-app\/fased-desktop$/m);
      assert.match(listing, /^\/usr\/bin\/fased-app$/m);
      assert.match(listing, /^\/usr\/bin\/fased-desktop$/m);
      assert.match(
        listing,
        /^\/usr\/share\/applications\/fased-app\.desktop$/m,
      );
      assert.match(
        listing,
        /^\/usr\/share\/icons\/hicolor\/scalable\/apps\/fased-app\.svg$/m,
      );
      const requires = execFileSync("rpm", ["-qp", "--requires", rpmPath], {
        encoding: "utf8",
        timeout: 20000,
      });
      assert.match(requires, /^gtk3$/m);
      assert.match(requires, /^webkit2gtk4\.1$/m);
      out.checked.push(rpmName);
    }
    const appImageName = files.find(
      (f) => f.endsWith(".AppImage") && matchesLinuxArch(f),
    );
    if (appImageName) {
      const appImagePath = path.join(packagesDir, appImageName);
      const extractRoot = path.join(workDir, "appimage-extract");
      mkdirSync(extractRoot, { recursive: true, mode: 0o700 });
      try {
        chmodSync(appImagePath, 0o755);
        execFileSync(appImagePath, ["--appimage-extract"], {
          cwd: extractRoot,
          timeout: 60000,
          stdio: "pipe",
        });
        const libDir = path.join(
          extractRoot,
          "squashfs-root",
          "usr",
          "lib",
          "fased-app",
        );
        verifyDesktopVersions(
          path.join(libDir, "fased-app"),
          path.join(libDir, "fased-desktop"),
          requiredManifest?.version,
        );
        out.desktopBinaryVerified = true;
        out.checked.push(appImageName);
      } finally {
        rmSync(extractRoot, { recursive: true, force: true });
      }
    }
  } else if (process.platform === "darwin") {
    const dmgName = files.find((f) => /^fased-app-macos.*\.dmg$/.test(f));
    if (dmgName) {
      const dmgPath = path.join(packagesDir, dmgName);
      const mountPoint = path.join(workDir, "dmg-mount");
      mkdirSync(mountPoint, { recursive: true, mode: 0o700 });
      let mounted = false;
      try {
        execFileSync(
          "hdiutil",
          [
            "attach",
            "-nobrowse",
            "-readonly",
            "-mountpoint",
            mountPoint,
            dmgPath,
          ],
          { timeout: 60000, stdio: "pipe" },
        );
        mounted = true;
        const appPath = path.join(mountPoint, "Fased App.app");
        execFileSync(
          "plutil",
          ["-lint", path.join(appPath, "Contents", "Info.plist")],
          { timeout: 10000, stdio: "pipe" },
        );
        const macosDir = path.join(appPath, "Contents", "MacOS");
        verifyDesktopVersions(
          path.join(macosDir, "fased-app"),
          path.join(macosDir, "fased-desktop"),
          requiredManifest?.version,
        );
        out.desktopBinaryVerified = true;
        if (nativeMeta?.signed) {
          execFileSync(
            "codesign",
            ["--verify", "--deep", "--strict", "--verbose=2", appPath],
            { timeout: 30000, stdio: "pipe" },
          );
          execFileSync(
            "codesign",
            ["--verify", "--strict", "--verbose=2", dmgPath],
            { timeout: 30000, stdio: "pipe" },
          );
        }
        if (nativeMeta?.notarized) {
          execFileSync("xcrun", ["stapler", "validate", dmgPath], {
            timeout: 30000,
            stdio: "pipe",
          });
        }
        out.checked.push(dmgName);
      } finally {
        if (mounted) {
          try {
            execFileSync("hdiutil", ["detach", mountPoint, "-force"], {
              timeout: 30000,
              stdio: "pipe",
            });
          } catch {
            // Best effort cleanup.
          }
        }
      }
    }
  } else if (process.platform === "win32") {
    const renderedPs1 = path.join(cliDir, "install.ps1");
    execFileSync(
      "pwsh",
      [
        "-NoProfile",
        "-Command",
        `$errors=$null;$tokens=$null;[void][System.Management.Automation.Language.Parser]::ParseFile('${renderedPs1.replaceAll("'", "''")}',[ref]$tokens,[ref]$errors);if($errors.Count -gt 0){throw $errors[0].ToString()}`,
      ],
      { timeout: 20000, stdio: "pipe" },
    );
    const setupName = files.find((f) =>
      /^fased-app-windows-setup.*\.exe$/i.test(f),
    );
    if (setupName) {
      const setupPath = path.join(packagesDir, setupName);
      const st = statSync(setupPath);
      assert.ok(st.size > 0, "Windows installer exe must not be empty");
      if (!requiredManifest && nativeMeta?.files?.[setupName]) {
        assert.equal(
          sha256Hex(readFileSync(setupPath)),
          nativeMeta.files[setupName].sha256,
        );
      }
      if (nativeMeta?.signed) {
        const signtool = findWindowsSigntool();
        execFileSync(signtool, buildWindowsSigntoolVerifyArgs(setupPath), {
          timeout: 30000,
          stdio: "pipe",
        });
      }
      out.checked.push(setupName);
    }
    const portableZipName = files.find((f) =>
      new RegExp(
        `^fased-app-windows-${arch || "(?:amd64|arm64)"}\\.zip$`,
        "i",
      ).test(f),
    );
    if (portableZipName) {
      const portableZipPath = path.join(packagesDir, portableZipName);
      const extractRoot = path.join(workDir, "win-portable-extract");
      mkdirSync(extractRoot, { recursive: true, mode: 0o700 });
      try {
        execFileSync(
          "pwsh",
          [
            "-NoProfile",
            "-Command",
            `Expand-Archive -LiteralPath '${portableZipPath.replaceAll("'", "''")}' -DestinationPath '${extractRoot.replaceAll("'", "''")}' -Force`,
          ],
          { timeout: 60000, stdio: "pipe" },
        );
        const candidates = [
          path.join(
            extractRoot,
            `fased-app-windows-${arch}`,
            "fased-desktop.exe",
          ),
          path.join(extractRoot, "fased-desktop.exe"),
        ];
        const desktopBin = candidates.find((c) => existsSync(c));
        assert.ok(
          desktopBin,
          `Portable zip ${portableZipName} missing fased-desktop.exe`,
        );
        verifyDesktopVersions(
          path.join(path.dirname(desktopBin), "fased-app.exe"),
          desktopBin,
          requiredManifest?.version,
        );
        out.desktopBinaryVerified = true;
        out.checked.push(portableZipName);
      } finally {
        rmSync(extractRoot, { recursive: true, force: true });
      }
    }
  }
  assert.ok(arch === "amd64" || arch === "arm64");
  if (requiredManifest) {
    assert.equal(out.checked.length, files.length, "Incomplete desktop smoke");
    assert.ok(out.desktopBinaryVerified, "Desktop version probe required");
  }
  out.cliOnly = out.checked.length === 0;
  return out;
}

/** Require native artifacts only on the desktop matrix. CLI hosts may omit them. */
export function parseSmokeArgs(argv = process.argv.slice(2)) {
  const opts = {};
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i];
    if (arg === "--require-desktop") opts.requireDesktop = true;
    else if (arg === "--cli-dir" && argv[i + 1]) {
      opts.cliDir = path.resolve(argv[++i]);
    } else if (arg === "--upgrade-cli-dir" && argv[i + 1]) {
      opts.upgradeCliDir = path.resolve(argv[++i]);
    } else if (
      (arg === "--desktop-dir" || arg === "--packages-dir") &&
      argv[i + 1]
    ) {
      opts.packagesDir = path.resolve(argv[++i]);
    } else if (arg === "--output" && argv[i + 1]) {
      opts.outputPath = path.resolve(argv[++i]);
    } else {
      throw new Error(`Unknown or incomplete smoke argument: ${arg}`);
    }
  }
  return opts;
}

function resolveInstalledPaths() {
  if (process.platform === "win32") {
    const localAppData =
      process.env.LOCALAPPDATA || path.join(os.homedir(), "AppData", "Local");
    const baseRoot = path.join(localAppData, "Fased App");
    return {
      binary: path.join(baseRoot, "app", "fased-app.exe"),
      shim: path.join(baseRoot, "bin", "fased.cmd"),
      signer: "",
    };
  }
  if (process.platform === "darwin") {
    return {
      binary: path.join(
        os.homedir(),
        "Library",
        "Application Support",
        "Fased App",
        "app",
        "fased-app",
      ),
      shim: path.join(os.homedir(), ".local", "bin", "fased"),
      signer: "",
    };
  }
  const dataBase = path.join(
    process.env.XDG_DATA_HOME || path.join(os.homedir(), ".local", "share"),
    "fased-app",
  );
  return {
    binary: path.join(dataBase, "fased-app"),
    signer: "",
    shim: path.join(os.homedir(), ".local", "bin", "fased"),
  };
}

/** Executes an arbitrary executable asynchronously with hard timeout and process-tree cleanup. */
export async function runBinaryCommand(
  command,
  args = [],
  { timeoutMs = 45000, env = process.env } = {},
) {
  return await new Promise((resolve, reject) => {
    const child = spawn(command, args, {
      stdio: ["ignore", "pipe", "pipe"],
      env,
    });
    const stdoutChunks = [];
    const stderrChunks = [];
    let timedOut = false;
    let settled = false;
    let killTimer = null;

    const cleanupTimers = () => {
      clearTimeout(timer);
      if (killTimer) {
        clearTimeout(killTimer);
        killTimer = null;
      }
    };

    const timer = setTimeout(() => {
      timedOut = true;
      if (process.platform === "win32") {
        if (child.pid) {
          try {
            const killer = spawn(
              "taskkill",
              ["/T", "/F", "/PID", String(child.pid)],
              { stdio: "ignore" },
            );
            killer.on("error", () => {});
          } catch {
            // Best-effort process tree termination on timeout.
          }
        }
        return;
      }
      try {
        child.kill("SIGTERM");
      } catch {
        // Ignore if already exited.
      }
      killTimer = setTimeout(() => {
        try {
          child.kill("SIGKILL");
        } catch {
          // Ignore if already exited.
        }
      }, 3000);
      killTimer.unref?.();
    }, timeoutMs);
    timer.unref?.();

    child.stdout?.on("data", (chunk) => stdoutChunks.push(chunk));
    child.stderr?.on("data", (chunk) => stderrChunks.push(chunk));

    child.once("error", (err) => {
      if (settled) return;
      settled = true;
      cleanupTimers();
      reject(err);
    });

    child.once("close", (status, signal) => {
      if (settled) return;
      settled = true;
      cleanupTimers();
      resolve({
        status,
        signal,
        timedOut,
        stdout: Buffer.concat(stdoutChunks).toString("utf8"),
        stderr: Buffer.concat(stderrChunks).toString("utf8"),
      });
    });
  });
}

function invokeShim(installedPaths, args, opts = {}) {
  if (process.platform === "win32") {
    return runBinaryCommand(
      process.env.ComSpec || "cmd.exe",
      ["/c", installedPaths.shim, ...args],
      opts,
    );
  }
  return runBinaryCommand(installedPaths.shim, args, opts);
}

/** Executes an installer script asynchronously so same-process loopback servers keep servicing requests. */
export async function runInstallerCommand(
  scriptPath,
  args,
  { timeoutMs = 90000 } = {},
) {
  const command = process.platform === "win32" ? "pwsh" : "bash";
  const commandArgs =
    process.platform === "win32"
      ? [
          "-NoProfile",
          "-ExecutionPolicy",
          "Bypass",
          "-File",
          scriptPath,
          ...args,
        ]
      : [scriptPath, ...args];
  return runBinaryCommand(command, commandArgs, { timeoutMs });
}

function collectWindowsInstallDiagnostic({ binaryPath, workDir }) {
  const parts = [];
  const taskXmlPath = path.join(path.dirname(binaryPath), "fased-app.task.xml");
  try {
    if (existsSync(taskXmlPath)) {
      const raw = readFileSync(taskXmlPath);
      const xmlText =
        raw[0] === 0xff && raw[1] === 0xfe
          ? raw.subarray(2).toString("utf16le")
          : raw.toString("utf8");
      const sid = xmlText.match(/<UserId>(S-[0-9-]+)<\/UserId>/)?.[1];
      if (sid) {
        const sch = spawnSync(
          "schtasks.exe",
          ["/Query", "/TN", `FasedApp-${sid}`, "/V", "/FO", "LIST"],
          { encoding: "utf8", timeout: 10000, maxBuffer: 64 * 1024 },
        );
        parts.push(
          `schtasks(/Query):\n${String(sch.stdout || "").slice(0, 4096)}\n${String(sch.stderr || "").slice(0, 1024)}`,
        );
      }
      parts.push(`taskXml:\n${xmlText.slice(0, 2048)}`);
    } else {
      parts.push(`taskXml missing at ${taskXmlPath}`);
    }
  } catch (err) {
    parts.push(
      `schtasks error: ${err instanceof Error ? err.message : String(err)}`,
    );
  }
  const diagDataDir = path.join(workDir, "win-diag-state");
  mkdirSync(diagDataDir, { recursive: true, mode: 0o700 });
  if (existsSync(binaryPath)) {
    const direct = spawnSync(
      binaryPath,
      ["serve", "--data-dir", diagDataDir, "--listen", "127.0.0.1:0"],
      { encoding: "utf8", timeout: 5000, maxBuffer: 64 * 1024 },
    );
    parts.push(
      `directCore(status=${direct.status}, signal=${direct.signal}, code=${direct.error?.code || ""}):\n${String(direct.stdout || "").slice(0, 2048)}\n${String(direct.stderr || "").slice(0, 2048)}`,
    );
  }
  return parts.join("\n---\n");
}

// Exercise a launch failure separately from rejection of an invalid archive.
// Use the installed binary's capabilities and quote the JSON as literal data.
export function buildFailingServiceFixture(info, dir) {
  if (process.platform === "win32") {
    // Windows services require a PE file. Compile only the disposable test
    // program, passing the probe response as data rather than source.
    const output = path.join(dir, "fail-service.exe");
    execFileSync(
      "powershell.exe",
      [
        "-NoProfile",
        "-NonInteractive",
        "-Command",
        `
$ErrorActionPreference = "Stop"
$source = @'
public class FailedService {
  public static int Main(string[] args) {
    if (args.Length != 2 || args[0] != "version" || args[1] != "--json") return 2;
    System.Console.WriteLine(System.Text.Encoding.UTF8.GetString(System.Convert.FromBase64String("CAPABILITIES")));
    return 0;
  }
}
'@
Add-Type -TypeDefinition ($source.Replace("CAPABILITIES",$env:PROBE_DATA)) -OutputAssembly $env:PROBE_EXE -OutputType ConsoleApplication
`,
      ],
      {
        timeout: 30000,
        env: {
          ...process.env,
          PROBE_EXE: output,
          PROBE_DATA: Buffer.from(JSON.stringify(info)).toString("base64"),
        },
      },
    );
    return readFileSync(output);
  }
  const metadata = JSON.stringify(info).replaceAll("'", "'\\''");
  return Buffer.from(`#!/bin/sh
if [ "$1" = version ] && [ "$2" = --json ]; then
  printf '%s\\n' '${metadata}'
  exit 0
fi
exit 2
`);
}

export async function runHostSmoke({
  requireDesktop = false,
  upgradeCliDir,
  cliDir = path.resolve(
    process.env.FASED_SMOKE_CLI_DIR || ".evidence/dual-track-cli",
  ),
  packagesDir = path.resolve(
    process.env.FASED_SMOKE_PACKAGES_DIR || ".evidence/packages",
  ),
  outputPath = "",
} = {}) {
  const { os: targetOS, arch: targetArch } = hostOsArch();
  const archiveExt = targetOS === "linux" ? "tar.gz" : "zip";
  const archiveName = `fased-app-${targetOS}-${targetArch}.${archiveExt}`;
  const manifestSummary = verifyChecksumsAndManifest(cliDir, archiveName);
  const archivePath = path.join(cliDir, archiveName);
  const archiveBytes = readFileSync(archivePath);
  const releaseVersion = manifestSummary.version;
  const next =
    upgradeCliDir && verifyChecksumsAndManifest(upgradeCliDir, archiveName);
  const upgradeBytes = next
    ? readFileSync(path.join(upgradeCliDir, archiveName))
    : archiveBytes;
  const upgradeVersion = next ? next.version : "9.9.8";

  const workDir = mkdtempSync(path.join(os.tmpdir(), "fased-dual-smoke-"));
  const installedPaths = resolveInstalledPaths();
  let winCertThumbprint = "";
  let winCertStore = "";
  let server = null;
  let installed = false;
  let preparedUbuntuPolicy = false;
  let liveScriptPath = "";

  try {
    const desktopCheck = verifyDesktopPackages({
      packagesDir,
      workDir,
      cliDir,
      arch: targetArch,
      requiredManifest: requireDesktop ? manifestSummary : undefined,
    });
    const tls = createLoopbackFixtureTLS(workDir);
    server = await startLoopbackArchiveServer({
      keyPem: tls.keyPem,
      certPem: tls.certPem,
      archiveName,
      archiveBytes,
    });

    if (process.platform === "win32") {
      const isAdminRaw = execFileSync(
        "pwsh",
        [
          "-NoProfile",
          "-Command",
          "([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)",
        ],
        { encoding: "utf8", timeout: 15000 },
      );
      // GitHub Windows runners run elevated; LocalMachine\Root avoids interactive confirmation dialogs.
      winCertStore =
        isAdminRaw.trim().toLowerCase() === "true"
          ? "Cert:\\LocalMachine\\Root"
          : "Cert:\\CurrentUser\\Root";
      const escapedCertPath = tls.certPath.replaceAll("'", "''");
      const thumbRaw = execFileSync(
        "pwsh",
        [
          "-NoProfile",
          "-Command",
          `(Import-Certificate -FilePath '${escapedCertPath}' -CertStoreLocation '${winCertStore}').Thumbprint`,
        ],
        { encoding: "utf8", timeout: 20000 },
      );
      winCertThumbprint = thumbRaw.trim();
      assert.match(winCertThumbprint, /^[A-Fa-f0-9]{40}$/);
    }

    const listenPort = await findFreeLoopbackPort();
    const tamperedScriptPath = path.join(
      workDir,
      process.platform === "win32" ? "tampered.ps1" : "tampered.sh",
    );
    liveScriptPath = path.join(
      workDir,
      process.platform === "win32" ? "live.ps1" : "live.sh",
    );

    if (process.platform === "win32") {
      const psTemplate = readFileSync(path.resolve("install.ps1"), "utf8");
      const tamperedRendered = renderWindowsEntry(psTemplate, {
        version: releaseVersion,
        fixture: true,
        targets: [
          {
            arch: targetArch,
            archive: archiveBytes,
            url: `https://127.0.0.1:${server.port}/tampered/${archiveName}`,
          },
        ],
      });
      writeFileSync(tamperedScriptPath, tamperedRendered, { mode: 0o600 });
      const liveRendered = renderWindowsEntry(psTemplate, {
        version: releaseVersion,
        fixture: true,
        targets: [
          {
            arch: targetArch,
            archive: archiveBytes,
            url: `https://127.0.0.1:${server.port}/${archiveName}`,
          },
        ],
      });
      writeFileSync(liveScriptPath, liveRendered, { mode: 0o600 });
    } else {
      const shTemplate = readFileSync(path.resolve("install.sh"), "utf8");
      const tamperedRendered = renderDualTrackCliEntry(shTemplate, {
        version: releaseVersion,
        fixture: true,
        ca: tls.certPem,
        targets: [
          {
            os: targetOS,
            arch: targetArch,
            archive: archiveBytes,
            url: `https://127.0.0.1:${server.port}/tampered/${archiveName}`,
          },
        ],
      });
      writeFileSync(tamperedScriptPath, tamperedRendered, { mode: 0o700 });
      const liveRendered = renderDualTrackCliEntry(shTemplate, {
        version: releaseVersion,
        fixture: true,
        ca: tls.certPem,
        targets: [
          {
            os: targetOS,
            arch: targetArch,
            archive: archiveBytes,
            url: `https://127.0.0.1:${server.port}/${archiveName}`,
          },
        ],
      });
      writeFileSync(liveScriptPath, liveRendered, { mode: 0o700 });
    }

    // 1. Tampered archive MUST be rejected before extraction/execution.
    const tamperRun = await runInstallerCommand(
      tamperedScriptPath,
      process.platform === "win32"
        ? ["-Local", "-NoAutostart", "-Listen", `127.0.0.1:${listenPort}`]
        : ["--local", "--no-autostart", "--listen", `127.0.0.1:${listenPort}`],
    );
    assert.notEqual(
      tamperRun.status,
      0,
      "Tampered installer run unexpectedly exited 0",
    );
    assert.match(
      `${tamperRun.stdout}\n${tamperRun.stderr}`,
      /checksum differs/i,
    );
    assert.equal(
      existsSync(installedPaths.binary),
      false,
      "Binary should not exist after tampered rejection",
    );

    // 2. Valid archive installs, passes /api/v1/health, version --json, shim, and status.
    const liveArgs =
      process.platform === "win32"
        ? ["-Local", "-NoAutostart", "-Listen", `127.0.0.1:${listenPort}`]
        : ["--local", "--no-autostart", "--listen", `127.0.0.1:${listenPort}`];
    if (
      process.platform === "linux" &&
      process.env.GITHUB_ACTIONS === "true" &&
      !existsSync("/etc/apparmor.d/fased-app-bwrap-v1")
    ) {
      liveArgs.push("--prepare-host");
      preparedUbuntuPolicy = true;
    }
    const liveRun = await runInstallerCommand(liveScriptPath, liveArgs);
    if (existsSync(installedPaths.binary)) {
      installed = true;
    }
    if (liveRun.status !== 0 && process.platform === "win32") {
      const winDiag = collectWindowsInstallDiagnostic({
        binaryPath: installedPaths.binary,
        workDir,
      });
      assert.equal(
        liveRun.status,
        0,
        `Live install failed (exit ${liveRun.status}):\n${liveRun.stdout}\n${liveRun.stderr}\n${winDiag}`,
      );
    }
    assert.equal(
      liveRun.status,
      0,
      `Live install failed (exit ${liveRun.status}):\n${liveRun.stdout}\n${liveRun.stderr}`,
    );
    installed = true;

    const healthBody = await pollHealthOk(listenPort);
    assert.ok(existsSync(installedPaths.binary), "Installed binary missing");
    assert.ok(existsSync(installedPaths.shim), "Installed CLI shim missing");
    if (installedPaths.signer) {
      accessSync(installedPaths.signer, fsConstants.X_OK);
    }

    const installedVersion = () =>
      JSON.parse(
        execFileSync(installedPaths.binary, ["version", "--json"], {
          encoding: "utf8",
          timeout: 10000,
        }),
      );
    assert.equal(installedVersion().version, manifestSummary.version);
    const originalBinarySha = sha256Hex(readFileSync(installedPaths.binary));

    // 3. Verify identical unified CLI interface across Linux, macOS, and Windows via installed shim.
    const shimHelp = await invokeShim(installedPaths, ["--help"], {
      timeoutMs: 15000,
    });
    assert.equal(
      shimHelp.status,
      0,
      `fased --help failed (exit ${shimHelp.status}): ${shimHelp.stderr}`,
    );
    assert.match(shimHelp.stdout, /Fased Unified Trading OS/);
    assert.match(shimHelp.stdout, /Usage:\s+fased <command>/);
    for (const verb of [
      "serve",
      "service",
      "update",
      "uninstall",
      "version",
      "status",
      "wallet",
      "tasks",
      "doctor",
      "server",
    ]) {
      assert.ok(
        shimHelp.stdout.includes(verb),
        `fased --help missing canonical command ${verb}: ${shimHelp.stdout}`,
      );
    }

    const shimVer = await invokeShim(installedPaths, ["version", "--json"], {
      timeoutMs: 15000,
    });
    assert.equal(
      shimVer.status,
      0,
      `fased version --json failed: ${shimVer.stderr}`,
    );
    assert.equal(JSON.parse(shimVer.stdout).version, manifestSummary.version);

    const shimStatus = await invokeShim(installedPaths, ["status"], {
      timeoutMs: 20000,
    });
    assert.equal(
      shimStatus.status,
      0,
      `fased status failed: ${shimStatus.stderr}`,
    );
    assert.equal(typeof JSON.parse(shimStatus.stdout), "object");

    // 4. Exercise OS service lifecycle (status -> stop -> start -> restart) via installed CLI.
    const svcStatus1 = await invokeShim(installedPaths, ["service", "status"], {
      timeoutMs: 20000,
    });
    assert.equal(
      svcStatus1.status,
      0,
      `fased service status failed: ${svcStatus1.stderr}`,
    );
    const parsedSvc1 = JSON.parse(svcStatus1.stdout);
    assert.equal(parsedSvc1.installed, true);
    assert.equal(parsedSvc1.active, true);

    const svcStop = await invokeShim(installedPaths, ["service", "stop"], {
      timeoutMs: 30000,
    });
    assert.equal(
      svcStop.status,
      0,
      `fased service stop failed: ${svcStop.stderr}`,
    );
    const svcStatusStopped = await invokeShim(
      installedPaths,
      ["service", "status"],
      { timeoutMs: 20000 },
    );
    assert.equal(svcStatusStopped.status, 0);
    assert.equal(JSON.parse(svcStatusStopped.stdout).active, false);

    const svcStart = await invokeShim(installedPaths, ["service", "start"], {
      timeoutMs: 30000,
    });
    if (svcStart.status !== 0 && process.platform === "win32") {
      const winDiag = collectWindowsInstallDiagnostic({
        binaryPath: installedPaths.binary,
        workDir,
      });
      assert.equal(
        svcStart.status,
        0,
        `fased service start failed: ${svcStart.stderr}\n${winDiag}`,
      );
    }
    assert.equal(
      svcStart.status,
      0,
      `fased service start failed: ${svcStart.stderr}`,
    );
    await pollHealthOk(listenPort);

    const svcRestart = await invokeShim(
      installedPaths,
      ["service", "restart"],
      { timeoutMs: 30000 },
    );
    if (svcRestart.status !== 0 && process.platform === "win32") {
      const winDiag = collectWindowsInstallDiagnostic({
        binaryPath: installedPaths.binary,
        workDir,
      });
      assert.equal(
        svcRestart.status,
        0,
        `fased service restart failed: ${svcRestart.stderr}\n${winDiag}`,
      );
    }
    assert.equal(
      svcRestart.status,
      0,
      `fased service restart failed: ${svcRestart.stderr}`,
    );
    await pollHealthOk(listenPort);

    // A single archive tests the swap. A second inventory also proves a version transition.
    const goodKey = createEphemeralEd25519Keypair();
    const wrongKey = createEphemeralEd25519Keypair();
    // Identical retries must retain the exact signed bytes, including the dates.
    const issuedAt = Math.floor(Date.now() / 1000);
    const runUpdate = (version, payload, key = goodKey) => {
      const fixture = buildSignedUpdateReleaseFixture({
        version,
        targetOS,
        targetArch,
        archiveName,
        archiveBytes: payload,
        privateKey: goodKey.privateKey,
        issuedAt,
      });
      const root = `/update-${version}`;
      const manifest = `${root}/desktop-release-manifest.json`;
      server.setRoute(manifest, fixture.manifestBytes, "application/json");
      server.setRoute(`${manifest}.sig`, fixture.sigBytes, "text/plain");
      server.setRoute(
        `${root}/SHA256SUMS.txt`,
        fixture.sumsBytes,
        "text/plain",
      );
      server.setRoute(
        `${root}/${archiveName}`,
        fixture.archiveBytes,
        "application/octet-stream",
      );
      return invokeShim(
        installedPaths,
        [
          "update",
          "self",
          "--manifest-url",
          `https://127.0.0.1:${server.port}${manifest}`,
          "--allow-loopback-mirror",
          "--ca-cert",
          tls.certPath,
          "--pubkey-hex",
          key.publicKeyHex,
          "--json",
        ],
        { timeoutMs: 90000 },
      );
    };
    const initial = JSON.parse(healthBody);
    assert.ok(initial.instanceId);
    const verifyRecovery = async (expectedVersion, digest) => {
      const health = JSON.parse(await pollHealthOk(listenPort));
      assert.equal(health.status, "ok");
      assert.equal(health.instanceId, initial.instanceId);
      assert.equal(health.version, expectedVersion);
      assert.equal(health.capabilities.financialExecution, false);
      assert.equal(health.capabilities.walletSigner, false);
      assert.equal(sha256Hex(readFileSync(installedPaths.binary)), digest);
    };

    const wrongKeyRun = await runUpdate(upgradeVersion, upgradeBytes, wrongKey);
    assert.notEqual(
      wrongKeyRun.status,
      0,
      "update self with wrong Ed25519 key unexpectedly succeeded",
    );
    assert.match(
      `${wrongKeyRun.stdout}\n${wrongKeyRun.stderr}`,
      /signature verification failed/i,
    );
    assert.equal(
      sha256Hex(readFileSync(installedPaths.binary)),
      originalBinarySha,
      "Binary changed after wrong Ed25519 key rejection",
    );

    const verifyCurrent = async (version) => {
      const repeat = await runUpdate(version, upgradeBytes);
      assert.equal(repeat.status, 0, repeat.stderr);
      const current = JSON.parse(repeat.stdout);
      assert.equal(current.signatureVerified, true);
      assert.equal(current.updateAvailable, false);
      assert.equal(current.applied, false);
    };
    // A synthetic upgrade raises the floor above the embedded version.
    if (!next) await verifyCurrent(releaseVersion);

    // 5b. Authentic signed upgrade MUST apply atomically, verify Ed25519, and keep service healthy.
    const goodUpgradeRun = await runUpdate(upgradeVersion, upgradeBytes);
    assert.equal(
      goodUpgradeRun.status,
      0,
      `Signed update self failed (exit ${goodUpgradeRun.status}):\n${goodUpgradeRun.stdout}\n${goodUpgradeRun.stderr}`,
    );
    const goodUpgradeRes = JSON.parse(goodUpgradeRun.stdout);
    assert.equal(goodUpgradeRes.applied, true);
    assert.equal(goodUpgradeRes.signatureVerified, true);
    assert.equal(goodUpgradeRes.latestVersion, upgradeVersion);
    assert.ok(!goodUpgradeRes.rolledBack);
    const currentSha = sha256Hex(readFileSync(installedPaths.binary));
    const currentVersion = next ? next.version : releaseVersion;
    if (next) {
      assert.notEqual(currentSha, originalBinarySha);
      assert.notEqual(currentVersion, initial.version);
    } else {
      assert.equal(currentSha, originalBinarySha);
    }
    await verifyRecovery(currentVersion, currentSha);
    if (next) await verifyCurrent(currentVersion);
    await verifyRecovery(currentVersion, currentSha);

    const binName =
      process.platform === "win32" ? "fased-app.exe" : "fased-app";
    const entry = `fased-app-${targetOS}-${targetArch}/${binName}`;
    const pack = (body) =>
      archiveExt === "tar.gz"
        ? buildSingleFileTarGz(entry, body, 0o755)
        : buildSingleFileZip(entry, body);
    const invalid = await runUpdate(
      "9.9.9",
      pack(Buffer.from("invalid executable\n")),
    );
    assert.notEqual(invalid.status, 0);
    const denied = JSON.parse(invalid.stdout);
    assert.equal(denied.signatureVerified, true);
    assert.match(denied.preflightError, /blocked before service stop/);
    assert.equal(denied.applied, false);
    assert.ok(!denied.rolledBack);
    await verifyRecovery(currentVersion, currentSha);

    // The upgrade may have changed the capability contract. Fail at launch,
    // after the installed updater accepts the current binary's probe response.
    const currentInfo = installedVersion();
    assert.equal(currentInfo.version, currentVersion);
    const failure = buildFailingServiceFixture(
      {
        ...currentInfo,
        version: "9.9.10",
      },
      workDir,
    );
    const rollbackRun = await runUpdate("9.9.10", pack(failure));
    assert.notEqual(
      rollbackRun.status,
      0,
      "Fault-injected update self unexpectedly exited 0",
    );
    const rollbackRes = JSON.parse(rollbackRun.stdout);
    assert.equal(rollbackRes.rolledBack, true, rollbackRun.stderr);
    assert.equal(rollbackRes.applied, false);
    assert.ok(
      typeof rollbackRes.rollbackReason === "string" &&
        rollbackRes.rollbackReason.length > 0,
      "Rollback receipt missing rollbackReason",
    );
    assert.doesNotMatch(
      rollbackRun.stderr,
      /rollback encountered errors/i,
      `Rollback hit recovery errors:\nstdout: ${rollbackRun.stdout}\nstderr: ${rollbackRun.stderr}`,
    );
    assert.equal(rollbackRes.signatureVerified, true);
    assert.match(rollbackRes.rollbackReason, /post-swap activation/);
    try {
      await verifyRecovery(currentVersion, currentSha);
    } catch (err) {
      const diag =
        process.platform === "win32"
          ? `\n${collectWindowsInstallDiagnostic({ binaryPath: installedPaths.binary, workDir })}`
          : "";
      throw new Error(
        `Post-rollback health check failed: ${err instanceof Error ? err.message : String(err)}\nrollbackRun stderr:\n${rollbackRun.stderr}${diag}`,
      );
    }

    const stale = await runUpdate(upgradeVersion, upgradeBytes);
    assert.notEqual(stale.status, 0);
    assert.match(stale.stderr, /conflicts with release history/i);
    await verifyRecovery(currentVersion, currentSha);
    const statusRun = await runInstallerCommand(
      liveScriptPath,
      process.platform === "win32"
        ? ["-Local", "-Status"]
        : ["--local", "--status"],
      { timeoutMs: 30000 },
    );
    assert.equal(
      statusRun.status,
      0,
      `Status check failed:\n${statusRun.stdout}\n${statusRun.stderr}`,
    );

    const uninstallRun = await runInstallerCommand(
      liveScriptPath,
      process.platform === "win32"
        ? ["-Local", "-Uninstall"]
        : ["--local", "--uninstall"],
      { timeoutMs: 45000 },
    );
    assert.equal(
      uninstallRun.status,
      0,
      `Uninstall failed:\n${uninstallRun.stdout}\n${uninstallRun.stderr}`,
    );
    installed = false;
    assert.equal(
      existsSync(installedPaths.binary),
      false,
      "Installed binary remained after --uninstall",
    );

    const receipt = {
      result: "PASS",
      platform: process.platform,
      arch: process.arch,
      target: `${targetOS}-${targetArch}`,
      version: manifestSummary.version,
      archiveName,
      manifestSummary,
      desktopCheck,
      tamperRejected: true,
      liveHealthStatus: 200,
      healthBodyLength: healthBody.length,
      binaryVerified: true,
      shimVerified: true,
      serviceLifecycleVerified: true,
      wrongKeyRejected: true,
      signedUpgradeVerified: Boolean(next),
      signedSwapVerified: true,
      installedVersion: currentVersion,
      repeatVerified: true,
      preflightRejected: true,
      instancePreserved: true,
      autoRollbackVerified: true,
      desktopBinaryVerified: desktopCheck.desktopBinaryVerified,
      statusVerified: true,
      uninstallVerified: true,
      timestamp: new Date().toISOString(),
    };
    const receiptPath =
      outputPath ||
      path.resolve(
        ".evidence",
        `dual-track-host-smoke-${process.platform}-${process.arch}.json`,
      );
    mkdirSync(path.dirname(receiptPath), { recursive: true });
    writeFileSync(receiptPath, JSON.stringify(receipt, null, 2) + "\n", {
      mode: 0o600,
    });
    return receipt;
  } finally {
    if (installed && liveScriptPath) {
      try {
        await runInstallerCommand(
          liveScriptPath,
          process.platform === "win32"
            ? ["-Local", "-Uninstall"]
            : ["--local", "--uninstall"],
          { timeoutMs: 45000 },
        );
      } catch {
        // Best-effort uninstall in finally.
      }
    }
    if (preparedUbuntuPolicy) {
      try {
        await cleanupUbuntuPreparation();
      } catch {
        // Best-effort Ubuntu AppArmor teardown in finally.
      }
    }
    try {
      if (existsSync(installedPaths.shim)) {
        unlinkSync(installedPaths.shim);
      }
    } catch {
      // Best-effort shim cleanup.
    }
    if (winCertThumbprint && winCertStore) {
      try {
        execFileSync(
          "pwsh",
          [
            "-NoProfile",
            "-Command",
            `Remove-Item -LiteralPath '${winCertStore}\\${winCertThumbprint}' -Force -ErrorAction SilentlyContinue`,
          ],
          { timeout: 15000, stdio: "ignore" },
        );
      } catch {
        // Best-effort cert store cleanup.
      }
    }
    if (server) {
      await server.close();
    }
    rmSync(workDir, { recursive: true, force: true });
  }
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  const receipt = await runHostSmoke(parseSmokeArgs());
  console.log(JSON.stringify(receipt, null, 2));
}
