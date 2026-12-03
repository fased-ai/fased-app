import test from "node:test";
import assert from "node:assert/strict";
import { createHash, verify as cryptoVerify } from "node:crypto";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import https from "node:https";
import os from "node:os";
import path from "node:path";
import {
  buildSignedUpdateReleaseFixture,
  buildSingleFileTarGz,
  buildSingleFileZip,
  createEphemeralEd25519Keypair,
  createLoopbackFixtureTLS,
  parseSmokeArgs,
  resolveOpenSSLBinary,
  runBinaryCommand,
  runInstallerCommand,
  startLoopbackArchiveServer,
  verifyChecksumsAndManifest,
  verifyDesktopPackages,
} from "./smoke-dual-track-installers.mjs";

const sha256Hex = (buf) => createHash("sha256").update(buf).digest("hex");

test("verifyChecksumsAndManifest validates authentic files and rejects tampering", () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "fased-smoke-sums-"));
  try {
    const fileA = Buffer.from("sample-cli-archive-bytes");
    const fileB = Buffer.from("#!/bin/bash\necho ok\n");
    writeFileSync(path.join(dir, "fased-app-linux-amd64.tar.gz"), fileA);
    writeFileSync(path.join(dir, "install-cli.sh"), fileB);
    writeFileSync(
      path.join(dir, "desktop-release-manifest.json"),
      JSON.stringify({
        schemaVersion: 1,
        version: "0.1.36",
        releaseTag: "v0.1.36-desktop",
        source: "a".repeat(40),
        signed: false,
        assets: {
          "fased-app-linux-amd64.tar.gz": {
            url: "https://github.com/fased-ai/fased-app/releases/download/v0.1.36-desktop/fased-app-linux-amd64.tar.gz",
            sha256: sha256Hex(fileA),
            bytes: fileA.length,
            os: "linux",
            arch: "amd64",
            kind: "cli",
          },
          "install-cli.sh": {
            url: "https://github.com/fased-ai/fased-app/releases/download/v0.1.36-desktop/install-cli.sh",
            sha256: sha256Hex(fileB),
            bytes: fileB.length,
            os: "all",
            arch: "all",
            kind: "installer",
          },
        },
      }),
    );
    writeFileSync(
      path.join(dir, "SHA256SUMS.txt"),
      [
        `${sha256Hex(fileA)}  fased-app-linux-amd64.tar.gz`,
        `${sha256Hex(fileB)}  install-cli.sh`,
      ].join("\n") + "\n",
    );

    const res = verifyChecksumsAndManifest(dir);
    assert.equal(res.version, "0.1.36");
    assert.equal(res.verifiedSumsCount, 2);
    assert.equal(res.verifiedManifestCount, 2);

    // Corrupting the archive must fail closed.
    writeFileSync(
      path.join(dir, "fased-app-linux-amd64.tar.gz"),
      Buffer.from("corrupted"),
    );
    assert.throws(() => verifyChecksumsAndManifest(dir), /SHA-256 mismatch/);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("createLoopbackFixtureTLS and startLoopbackArchiveServer serve exact and tampered payloads cleanly", async () => {
  const workDir = mkdtempSync(path.join(os.tmpdir(), "fased-smoke-tls-"));
  let server = null;
  try {
    const tls = createLoopbackFixtureTLS(workDir);
    const archiveBytes = Buffer.from("fased-archive-payload-for-tls-test");
    server = await startLoopbackArchiveServer({
      keyPem: tls.keyPem,
      certPem: tls.certPem,
      archiveName: "test-pkg.tar.gz",
      archiveBytes,
    });

    const getBytes = (reqPath) =>
      new Promise((resolve, reject) => {
        const req = https.get(
          {
            host: "127.0.0.1",
            port: server.port,
            path: reqPath,
            ca: tls.certPem,
          },
          (res) => {
            const chunks = [];
            res.on("data", (c) => chunks.push(c));
            res.on("end", () =>
              resolve({ status: res.statusCode, body: Buffer.concat(chunks) }),
            );
          },
        );
        req.on("error", reject);
      });

    const good = await getBytes("/test-pkg.tar.gz");
    assert.equal(good.status, 200);
    assert.deepEqual(good.body, archiveBytes);

    const bad = await getBytes("/tampered/test-pkg.tar.gz");
    assert.equal(bad.status, 200);
    assert.notDeepEqual(bad.body, archiveBytes);
    assert.equal(bad.body.length, archiveBytes.length);

    // Verify runInstallerCommand does not block the event loop hosting the HTTPS server.
    const scriptPath = path.join(
      workDir,
      process.platform === "win32" ? "fetch-child.ps1" : "fetch-child.sh",
    );
    const outPath = path.join(workDir, "fetched.bin");
    if (process.platform === "win32") {
      writeFileSync(
        scriptPath,
        [
          `$out = '${outPath.replaceAll("'", "''")}'`,
          `$ca = '${tls.certPath.replaceAll("'", "''")}'`,
          `curl.exe --fail --silent --show-error --cacert $ca -o $out 'https://127.0.0.1:${server.port}/test-pkg.tar.gz'`,
          `if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }`,
        ].join("\n"),
        { mode: 0o600 },
      );
    } else {
      writeFileSync(
        scriptPath,
        [
          "#!/usr/bin/env bash",
          "set -euo pipefail",
          `curl --fail --silent --show-error --cacert '${tls.certPath}' -o '${outPath}' 'https://127.0.0.1:${server.port}/test-pkg.tar.gz'`,
        ].join("\n"),
        { mode: 0o700 },
      );
    }
    const childResult = await runInstallerCommand(scriptPath, [], {
      timeoutMs: 15000,
    });
    assert.equal(
      childResult.status,
      0,
      `runInstallerCommand failed: ${childResult.stderr}`,
    );
    assert.equal(childResult.timedOut, false);
    assert.equal(sha256Hex(readFileSync(outPath)), sha256Hex(archiveBytes));
  } finally {
    if (server) await server.close();
    rmSync(workDir, { recursive: true, force: true });
  }
});

test("resolveOpenSSLBinary probes cleanly across platforms without ReferenceError", () => {
  assert.equal(resolveOpenSSLBinary("linux"), "openssl");
  try {
    const bin = resolveOpenSSLBinary("win32");
    assert.ok(typeof bin === "string" && bin.length > 0);
  } catch (err) {
    assert.match(
      String(err),
      /Unable to locate openssl executable on Windows host/,
    );
  }
});

test("parseSmokeArgs and verifyDesktopPackages support CLI-only linux/arm64 hosts cleanly", () => {
  const parsed = parseSmokeArgs([
    "--cli-dir",
    "./dist-cli",
    "--desktop-dir",
    "./dist-pkg",
    "--output",
    "./out.json",
  ]);
  assert.equal(parsed.cliDir, path.resolve("./dist-cli"));
  assert.equal(parsed.packagesDir, path.resolve("./dist-pkg"));
  assert.equal(parsed.outputPath, path.resolve("./out.json"));
  assert.throws(() => parseSmokeArgs(["--unknown"]), /Unknown/);

  const workDir = mkdtempSync(path.join(os.tmpdir(), "fased-cli-only-smoke-"));
  try {
    const missing = verifyDesktopPackages({
      packagesDir: path.join(workDir, "absent"),
      workDir,
      cliDir: workDir,
      arch: "arm64",
    });
    assert.equal(missing.cliOnly, true);
    assert.deepEqual(missing.checked, []);

    if (process.platform === "linux") {
      // An amd64-only .deb in packagesDir must not break an arm64 CLI-only smoke pass.
      writeFileSync(path.join(workDir, "fased-app-linux-amd64.deb"), "dummy");
      const arm64Only = verifyDesktopPackages({
        packagesDir: workDir,
        workDir,
        cliDir: workDir,
        arch: "arm64",
      });
      assert.equal(arm64Only.cliOnly, true);
    }
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
});

test("buildSingleFileTarGz, buildSingleFileZip, and buildSignedUpdateReleaseFixture produce valid signed fixtures", () => {
  const workDir = mkdtempSync(path.join(os.tmpdir(), "fased-smoke-fixture-"));
  try {
    const payload = Buffer.from("#!/bin/sh\necho ok\n");
    const tgz = buildSingleFileTarGz(
      "fased-app-linux-amd64/fased-app",
      payload,
      0o755,
    );
    const tgzPath = path.join(workDir, "test.tar.gz");
    writeFileSync(tgzPath, tgz);
    if (process.platform !== "win32") {
      const tarList = execFileSync("tar", ["-tzf", tgzPath], {
        encoding: "utf8",
      });
      assert.equal(tarList.trim(), "fased-app-linux-amd64/fased-app");
    }

    const zipBuf = buildSingleFileZip(
      "fased-app-windows-amd64/fased-app.exe",
      payload,
    );
    // Validate ZIP Local File Header + Central Directory + EOCD signatures and payload inclusion.
    assert.equal(zipBuf.readUInt32LE(0), 0x04034b50);
    assert.equal(zipBuf.readUInt32LE(zipBuf.length - 22), 0x06054b50);
    assert.ok(
      zipBuf.includes(Buffer.from("fased-app-windows-amd64/fased-app.exe")),
    );
    assert.ok(zipBuf.includes(payload));

    const kp = createEphemeralEd25519Keypair();
    assert.match(kp.publicKeyHex, /^[0-9a-f]{64}$/);
    const fixture = buildSignedUpdateReleaseFixture({
      version: "9.9.8",
      targetOS: "linux",
      targetArch: "amd64",
      archiveName: "fased-app-linux-amd64.tar.gz",
      archiveBytes: tgz,
      privateKey: kp.privateKey,
    });
    const manifest = JSON.parse(fixture.manifestBytes.toString("utf8"));
    assert.equal(manifest.version, "9.9.8");
    assert.equal(manifest.releaseTag, "v9.9.8-desktop");
    assert.equal(manifest.signed, true);
    assert.equal(
      fixture.sumsBytes.toString("utf8"),
      `${sha256Hex(tgz)}  fased-app-linux-amd64.tar.gz\n`,
    );
    const sigRaw = Buffer.from(
      fixture.sigBytes.toString("utf8").trim(),
      "base64",
    );
    assert.equal(sigRaw.length, 64);
    assert.equal(
      cryptoVerify(null, fixture.manifestBytes, kp.publicKey, sigRaw),
      true,
    );
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
});

test("startLoopbackArchiveServer setRoute and runBinaryCommand work for dynamic update routes and non-zero exits", async () => {
  const workDir = mkdtempSync(path.join(os.tmpdir(), "fased-smoke-routes-"));
  let server = null;
  try {
    const tls = createLoopbackFixtureTLS(workDir);
    const kp = createEphemeralEd25519Keypair();
    const archiveBytes = Buffer.from("upgrade-archive");
    const fixture = buildSignedUpdateReleaseFixture({
      version: "9.9.8",
      targetOS: "linux",
      targetArch: "amd64",
      archiveName: "fased-app-linux-amd64.tar.gz",
      archiveBytes,
      privateKey: kp.privateKey,
    });
    server = await startLoopbackArchiveServer({
      keyPem: tls.keyPem,
      certPem: tls.certPem,
      archiveName: "fased-app-linux-amd64.tar.gz",
      archiveBytes,
      extraRoutes: {
        "/update-good/desktop-release-manifest.json": {
          body: fixture.manifestBytes,
          contentType: "application/json",
        },
        "/update-good/desktop-release-manifest.json.sig": fixture.sigBytes,
      },
    });
    server.setRoute(
      "/update-good/SHA256SUMS.txt",
      fixture.sumsBytes,
      "text/plain",
    );

    const fetchRoute = (reqPath) =>
      new Promise((resolve, reject) => {
        const req = https.get(
          {
            host: "127.0.0.1",
            port: server.port,
            path: reqPath,
            ca: tls.certPem,
          },
          (res) => {
            const chunks = [];
            res.on("data", (c) => chunks.push(c));
            res.on("end", () =>
              resolve({ status: res.statusCode, body: Buffer.concat(chunks) }),
            );
          },
        );
        req.on("error", reject);
      });

    const mRes = await fetchRoute("/update-good/desktop-release-manifest.json");
    assert.equal(mRes.status, 200);
    assert.deepEqual(mRes.body, fixture.manifestBytes);

    const sRes = await fetchRoute("/update-good/SHA256SUMS.txt");
    assert.equal(sRes.status, 200);
    assert.deepEqual(sRes.body, fixture.sumsBytes);

    const failRun = await runBinaryCommand(
      process.execPath,
      ["-e", "process.exit(2)"],
      {
        timeoutMs: 10000,
      },
    );
    assert.equal(failRun.status, 2);
    assert.equal(failRun.timedOut, false);
  } finally {
    if (server) await server.close();
    rmSync(workDir, { recursive: true, force: true });
  }
});
