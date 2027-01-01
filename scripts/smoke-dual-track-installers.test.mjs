import test from "node:test";
import assert from "node:assert/strict";
import { createHash, verify as cryptoVerify } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import https from "node:https";
import os from "node:os";
import path from "node:path";
import {
  buildSignedUpdateReleaseFixture,
  buildFailingServiceFixture,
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
    writeFileSync(path.join(dir, "install.sh"), fileB);
    writeFileSync(
      path.join(dir, "desktop-release-manifest.json"),
      JSON.stringify({
        schemaVersion: 1,
        version: "0.1.36",
        releaseTag: "v0.1.36",
        source: "a".repeat(40),
        signed: false,
        assets: {
          "fased-app-linux-amd64.tar.gz": {
            url: "https://github.com/fased-ai/fased-app/releases/download/v0.1.36/fased-app-linux-amd64.tar.gz",
            sha256: sha256Hex(fileA),
            bytes: fileA.length,
            os: "linux",
            arch: "amd64",
            kind: "cli",
          },
          "install.sh": {
            url: "https://github.com/fased-ai/fased-app/releases/download/v0.1.36/install.sh",
            sha256: sha256Hex(fileB),
            bytes: fileB.length,
            os: "all",
            arch: "all",
            kind: "installer",
          },
        },
      }),
    );
    const manifest = readFileSync(
      path.join(dir, "desktop-release-manifest.json"),
    );
    const sumsPath = path.join(dir, "SHA256SUMS.txt");
    const lines = [
      `${sha256Hex(manifest)}  desktop-release-manifest.json`,
      `${sha256Hex(fileA)}  fased-app-linux-amd64.tar.gz`,
      `${sha256Hex(fileB)}  install.sh`,
    ];
    const save = (rows) => writeFileSync(sumsPath, rows.join("\n") + "\n");
    save(lines);

    const res = verifyChecksumsAndManifest(dir);
    assert.equal(res.version, "0.1.36");
    assert.equal(res.verifiedSumsCount, 3);
    assert.equal(res.verifiedManifestCount, 2);

    assert.throws(
      () => verifyChecksumsAndManifest(dir, "other.zip"),
      /missing CLI archive/i,
    );
    for (const rows of [
      lines.slice(1),
      lines.slice(0, 2),
      [...lines, lines[1]],
    ]) {
      save(rows);
      assert.throws(
        () => verifyChecksumsAndManifest(dir),
        /checksum inventory/i,
      );
    }
    save(lines);
    const changed = JSON.parse(manifest);
    delete changed.assets["install.sh"];
    const raw = JSON.stringify(changed);
    writeFileSync(path.join(dir, "desktop-release-manifest.json"), raw);
    save([
      `${sha256Hex(raw)}  desktop-release-manifest.json`,
      ...lines.slice(1),
    ]);
    assert.throws(() => verifyChecksumsAndManifest(dir), /checksum inventory/i);
    writeFileSync(path.join(dir, "desktop-release-manifest.json"), manifest);
    save(lines);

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
    "--upgrade-cli-dir",
    "./next-cli",
    "--desktop-dir",
    "./dist-pkg",
    "--output",
    "./out.json",
  ]);
  assert.equal(parsed.cliDir, path.resolve("./dist-cli"));
  assert.equal(parsed.upgradeCliDir, path.resolve("./next-cli"));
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
    const now = Math.floor(Date.now() / 1000);
    assert.ok(manifest.issuedAt <= now && now < manifest.expiresAt);
    assert.equal(manifest.version, "9.9.8");
    assert.equal(manifest.releaseTag, "v9.9.8");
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

test("Recovery fixture passes the capability probe and fails only on launch", async () => {
  const dir = mkdtempSync(path.join(os.tmpdir(), "fased-service-"));
  try {
    const binary = path.join(
      dir,
      process.platform === "win32" ? "fased-app.exe" : "fased-app",
    );
    const info = {
      version: "9.9.9",
      maintenanceProtocol: 1,
      label: "user's $HOME",
    };
    writeFileSync(binary, buildFailingServiceFixture(info, dir), {
      mode: 0o700,
    });
    const probe = await runBinaryCommand(binary, ["version", "--json"]);
    assert.equal(probe.status, 0);
    assert.deepEqual(JSON.parse(probe.stdout), info);
    const launch = await runBinaryCommand(binary, ["serve"]);
    assert.equal(launch.status, 2);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("required desktop smoke rejects missing packages before installation", () => {
  const workDir = mkdtempSync(path.join(os.tmpdir(), "fased-required-"));
  try {
    assert.throws(
      () =>
        verifyDesktopPackages({
          packagesDir: path.join(workDir, "missing"),
          workDir,
          arch: "amd64",
          requiredManifest: { version: "1.0.0", source: "abc" },
        }),
      /missing desktop packages/i,
    );
    assert.equal(parseSmokeArgs(["--require-desktop"]).requireDesktop, true);
  } finally {
    rmSync(workDir, { force: true, recursive: true });
  }
});

test("native smoke binds host, release, full package set and bytes before execution", async () => {
  const { verifyNativeInventory } =
    await import("./smoke-dual-track-installers.mjs");
  const dir = mkdtempSync(path.join(os.tmpdir(), "fased-inventory-"));
  const manifest = { version: "1.0.0", source: "abc" };
  const payload = Buffer.from("fixture");
  try {
    for (const [platform, names] of [
      [
        "linux",
        ["deb", "rpm", "AppImage"].map((ext) => "fased-app-linux-arm64." + ext),
      ],
      ["darwin", ["fased-app-macos-unsigned.dmg"]],
      [
        "win32",
        ["fased-app-windows-setup-unsigned.exe", "fased-app-windows-arm64.zip"],
      ],
    ]) {
      const meta = { ...manifest, platform, signed: false, files: {} };
      const check = () =>
        verifyNativeInventory(dir, names, meta, manifest, platform, "arm64");
      for (const name of names) {
        writeFileSync(path.join(dir, name), payload);
        meta.files[name] = {
          bytes: payload.length,
          sha256: sha256Hex(payload),
        };
      }
      check();
      for (const key of ["version", "source", "platform"]) {
        const original = meta[key];
        meta[key] = "wrong";
        assert.throws(check, new RegExp(key, "i"));
        meta[key] = original;
      }
      const first = names.shift();
      assert.throws(check, /missing/i);
      names.unshift(first);
      writeFileSync(path.join(dir, first), "altered");
      assert.throws(check, /digest/i);
      delete meta.files[first];
      assert.throws(check, /unlisted/i);
    }
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("host smoke requires a distinct upgrade before touching installed services", async () => {
  const { runHostSmoke } = await import("./smoke-dual-track-installers.mjs");
  await assert.rejects(
    runHostSmoke({ cliDir: "missing-base" }),
    /--upgrade-cli-dir/,
  );
  for (const name of ["dual-track-package", "multi-os-soak"]) {
    const workflow = readFileSync(
      new URL(`../.github/workflows/${name}.yml`, import.meta.url),
      "utf8",
    );
    assert.match(workflow, /build-dual-track-cli\.mjs --smoke-upgrade/);
    assert.match(
      workflow,
      /smoke-dual-track-installers\.mjs .*--upgrade-cli-dir \.evidence\/smoke-upgrade/,
    );
  }
});

test(
  "Linux installer smoke requires its own unlocked Secret Service",
  {
    skip: process.platform !== "linux",
  },
  () => {
    const workflow = readFileSync(
      new URL("../.github/workflows/dual-track-package.yml", import.meta.url),
      "utf8",
    );
    const job = workflow
      .split("\n  installer-host-smoke:")[1]
      .split("\n  assemble-release:")[0];
    const setup = job.split("      - name: Run real-host installer")[0];
    assert.match(setup, /apt-get install .*gnome-keyring/);
    const script = setup
      .split("      - name: Start disposable Linux Secret Service")[1]
      .split("run: |\n")[1];
    const dir = mkdtempSync(path.join(os.tmpdir(), "smoke-keyring-"));
    try {
      for (const state of ["busy", "timeout", "missing", "locked", "ready"]) {
        const result = spawnSync(
          "bash",
          [
            "-c",
            `
        sleep() { :; }
        busctl() {
          case "$*" in
            *NameHasOwner*) if [[ $STATE != busy && ! -f "$RUNNER_TEMP/$STATE" ]]; then echo 'b false'; else echo 'b true'; fi ;;
            *ReadAlias*) if [[ $STATE == missing ]]; then echo 'o "/"'; else echo 'o "/org/freedesktop/secrets/collection/login"'; fi ;;
            *Locked*) if [[ $STATE == locked ]]; then echo 'b true'; else echo 'b false'; fi ;;
            *) return 1 ;;
          esac
        }
        gnome-keyring-daemon() {
          echo started >&2
          [[ $STATE == timeout ]] || touch "$RUNNER_TEMP/$STATE"
          [[ $HOME == "$RUNNER_TEMP"/* && $* == "--unlock --components=secrets" ]] && read -r password && [[ -n $password ]]
        }
        ${script}
      `,
          ],
          {
            encoding: "utf8",
            env: { PATH: "/usr/bin:/bin", STATE: state, RUNNER_TEMP: dir },
          },
        );
        assert.equal(result.status === 0, state === "ready", state);
        assert.equal(
          result.stderr.includes("started"),
          state !== "busy",
          state,
        );
      }
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  },
);
