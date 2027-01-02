import { execFileSync } from "node:child_process";
import test from "node:test";
import assert from "node:assert/strict";
import {
  createHash,
  generateKeyPairSync,
  verify as cryptoVerify,
} from "node:crypto";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { appImageRuntimes } from "./linux-desktop-package.mjs";
import { buildDesktopReleaseManifest } from "./build-dual-track-cli.mjs";
import { bootstrapFiles, verifyInventory } from "./linux-trust.mjs";
import {
  assembleDualTrackRelease,
  signManifestBytes,
} from "./assemble-dual-track-release.mjs";

const sha256 = (buf) => createHash("sha256").update(buf).digest("hex");

function writeAsset(dir, name, content) {
  const buf = Buffer.from(content);
  writeFileSync(path.join(dir, name), buf);
  return { sha256: sha256(buf), bytes: buf.length };
}

function createFixtureDirs(root, { signed = false, badSource = false } = {}) {
  const source = "a".repeat(40);
  const cliDir = path.join(root, "cli");
  const desktopRoot = path.join(root, "desktop");
  const outDir = path.join(root, "release");
  mkdirSync(cliDir, { recursive: true });

  const cliAssets = {
    "fased-app-linux-amd64.tar.gz": {
      ...writeAsset(cliDir, "fased-app-linux-amd64.tar.gz", "cli-linux-amd64"),
      os: "linux",
      arch: "amd64",
      kind: "cli",
    },
    "fased-app-darwin-arm64.zip": {
      ...writeAsset(cliDir, "fased-app-darwin-arm64.zip", "cli-darwin-arm64"),
      os: "darwin",
      arch: "arm64",
      kind: "cli",
    },
    "fased-app-windows-amd64.zip": {
      ...writeAsset(cliDir, "fased-app-windows-amd64.zip", "cli-windows-amd64"),
      os: "windows",
      arch: "amd64",
      kind: "cli",
    },
    "install.sh": {
      ...writeAsset(cliDir, "install.sh", "#!/bin/bash\n"),
      os: "all",
      arch: "all",
      kind: "installer",
    },
    "install.ps1": {
      ...writeAsset(cliDir, "install.ps1", "# ps1\n"),
      os: "windows",
      arch: "all",
      kind: "installer",
    },
  };
  for (const os of ["linux", "darwin", "windows"])
    for (const arch of ["amd64", "arm64"])
      for (const ext of os === "darwin"
        ? ["zip", "tar.gz"]
        : [os === "linux" ? "tar.gz" : "zip"]) {
        const name = `fased-app-${os}-${arch}.${ext}`;
        cliAssets[name] ??= {
          ...writeAsset(cliDir, name, name),
          os,
          arch,
          kind: "cli",
        };
      }
  writeFileSync(
    path.join(cliDir, "desktop-release-manifest.json"),
    JSON.stringify(
      buildDesktopReleaseManifest({
        version: "0.1.38",
        releaseTag: "v0.1.38",
        source,
        signed: false,
        assets: cliAssets,
      }),
      null,
      2,
    ) + "\n",
  );

  // Linux desktop artifact dir
  const linuxDir = path.join(desktopRoot, "ubuntu-24.04");
  const linuxPkgs = path.join(linuxDir, "packages");
  mkdirSync(linuxPkgs, { recursive: true });
  const linuxMetaFiles = {
    "fased-app-linux-amd64.tar.gz": writeAsset(
      linuxPkgs,
      "fased-app-linux-amd64.tar.gz",
      "desktop-linux-portable",
    ),
    "fased-app-linux-amd64.deb": writeAsset(
      linuxPkgs,
      "fased-app-linux-amd64.deb",
      "deb-bytes",
    ),
    "fased-app-linux-amd64.AppImage": writeAsset(
      linuxPkgs,
      "fased-app-linux-amd64.AppImage",
      "appimage-bytes",
    ),
    "fased-app-linux-amd64.rpm": writeAsset(
      linuxPkgs,
      "fased-app-linux-amd64.rpm",
      "rpm-amd64-bytes",
    ),
  };
  writeFileSync(
    path.join(linuxDir, "native-package-result.json"),
    JSON.stringify({
      source,
      version: "0.1.38",
      platform: "linux",
      files: linuxMetaFiles,
      linuxPackages: { runtime: appImageRuntimes.amd64 },
      signed: false,
      notarized: false,
    }),
  );

  // Linux arm64 desktop artifact dir
  const linuxArmDir = path.join(desktopRoot, "ubuntu-24.04-arm");
  const linuxArmPkgs = path.join(linuxArmDir, "packages");
  mkdirSync(linuxArmPkgs, { recursive: true });
  const linuxArmMetaFiles = {
    "fased-app-linux-arm64.tar.gz": writeAsset(
      linuxArmPkgs,
      "fased-app-linux-arm64.tar.gz",
      "desktop-linux-arm64-portable",
    ),
    "fased-app-linux-arm64.deb": writeAsset(
      linuxArmPkgs,
      "fased-app-linux-arm64.deb",
      "deb-arm64-bytes",
    ),
    "fased-app-linux-arm64.rpm": writeAsset(
      linuxArmPkgs,
      "fased-app-linux-arm64.rpm",
      "rpm-arm64-bytes",
    ),
    "fased-app-linux-arm64.AppImage": writeAsset(
      linuxArmPkgs,
      "fased-app-linux-arm64.AppImage",
      "appimage-arm64-bytes",
    ),
  };
  writeFileSync(
    path.join(linuxArmDir, "native-package-result.json"),
    JSON.stringify({
      source,
      version: "0.1.38",
      platform: "linux",
      files: linuxArmMetaFiles,
      linuxPackages: { runtime: appImageRuntimes.arm64 },
      signed: false,
      notarized: false,
    }),
  );

  // macOS desktop artifact dir
  const macDir = path.join(desktopRoot, "macos-15");
  const macPkgs = path.join(macDir, "packages");
  mkdirSync(macPkgs, { recursive: true });
  const dmgName = signed
    ? "fased-app-macos.dmg"
    : "fased-app-macos-unsigned.dmg";
  const macMetaFiles = {
    "fased-app-darwin-arm64.zip": writeAsset(
      macPkgs,
      "fased-app-darwin-arm64.zip",
      "desktop-mac-portable",
    ),
    [dmgName]: writeAsset(macPkgs, dmgName, "dmg-bytes"),
  };
  writeFileSync(
    path.join(macDir, "native-package-result.json"),
    JSON.stringify({
      source: badSource ? "b".repeat(40) : source,
      version: "0.1.38",
      platform: "darwin",
      files: macMetaFiles,
      signed,
      notarized: signed,
    }),
  );

  // Windows desktop artifact dir
  const winDir = path.join(desktopRoot, "windows-2025");
  const winPkgs = path.join(winDir, "packages");
  mkdirSync(winPkgs, { recursive: true });
  const setupName = signed
    ? "fased-app-windows-setup.exe"
    : "fased-app-windows-setup-unsigned.exe";
  const winMetaFiles = {
    "fased-app-windows-amd64.zip": writeAsset(
      winPkgs,
      "fased-app-windows-amd64.zip",
      "desktop-win-portable",
    ),
    [setupName]: writeAsset(winPkgs, setupName, "setup-exe-bytes"),
  };
  writeFileSync(
    path.join(winDir, "native-package-result.json"),
    JSON.stringify({
      source,
      version: "0.1.38",
      platform: "win32",
      files: winMetaFiles,
      signed,
      notarized: false,
    }),
  );

  return { cliDir, desktopRoot, outDir };
}

function keepLinuxCLI(cliDir) {
  const file = path.join(cliDir, "desktop-release-manifest.json");
  const manifest = JSON.parse(readFileSync(file));
  for (const name of Object.keys(manifest.assets)) {
    if (name === "install.sh" || name === "fased-app-linux-amd64.tar.gz")
      continue;
    delete manifest.assets[name];
    rmSync(path.join(cliDir, name));
  }
  writeFileSync(file, JSON.stringify(manifest));
}

test("assembleDualTrackRelease merges CLI + 3-OS desktop packages without overwriting CLI pins", () => {
  const root = mkdtempSync(path.join(tmpdir(), "fased-assemble-"));
  try {
    const { cliDir, desktopRoot, outDir } = createFixtureDirs(root, {
      signed: false,
    });
    const summary = assembleDualTrackRelease({ cliDir, desktopRoot, outDir });
    assert.equal(summary.version, "0.1.38");
    assert.equal(summary.releaseTag, "v0.1.38");
    assert.equal(summary.signed, false);
    assert.deepEqual(summary.desktopPlatforms, ["darwin", "linux", "win32"]);

    const manifest = JSON.parse(
      readFileSync(path.join(outDir, "desktop-release-manifest.json"), "utf8"),
    );
    assert.equal(manifest.signed, false);

    // CLI archives remain untouched (no collision with desktop portable bundles).
    assert.equal(
      readFileSync(path.join(outDir, "fased-app-darwin-arm64.zip"), "utf8"),
      "cli-darwin-arm64",
    );
    assert.equal(
      readFileSync(path.join(outDir, "fased-desktop-darwin-arm64.zip"), "utf8"),
      "desktop-mac-portable",
    );
    assert.equal(
      manifest.assets["fased-app-linux-amd64.AppImage"].kind,
      "desktop",
    );
    assert.equal(manifest.assets["fased-app-linux-amd64.deb"].os, "linux");
    assert.equal(manifest.assets["fased-app-linux-amd64.rpm"].os, "linux");
    assert.equal(manifest.assets["fased-app-linux-amd64.rpm"].arch, "amd64");
    assert.equal(manifest.assets["fased-app-linux-arm64.deb"].arch, "arm64");
    assert.equal(manifest.assets["fased-app-linux-arm64.rpm"].arch, "arm64");
    assert.equal(
      manifest.assets["fased-app-linux-arm64.AppImage"].arch,
      "arm64",
    );
    assert.equal(
      manifest.assets["fased-desktop-linux-arm64.tar.gz"].arch,
      "arm64",
    );
    assert.equal(manifest.assets["fased-app-macos-unsigned.dmg"].arch, "arm64");
    assert.equal(
      manifest.assets["fased-app-windows-setup-unsigned.exe"].os,
      "windows",
    );
    assert.ok(existsSync(path.join(outDir, "SHA256SUMS.txt")));
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("assembleDualTrackRelease does not mark a release signed when only Apple and Windows are signed", () => {
  const root = mkdtempSync(path.join(tmpdir(), "fased-assemble-signed-"));
  try {
    const { cliDir, desktopRoot, outDir } = createFixtureDirs(root, {
      signed: true,
    });
    const summary = assembleDualTrackRelease({ cliDir, desktopRoot, outDir });
    assert.equal(summary.signed, false);
    const manifest = JSON.parse(
      readFileSync(path.join(outDir, "desktop-release-manifest.json"), "utf8"),
    );
    assert.equal(manifest.signed, false);
    assert.equal(manifest.signingByPlatform?.darwin?.signed, true);
    assert.equal(manifest.signingByPlatform?.windows?.signed, true);
    assert.equal(manifest.signingByPlatform?.linux?.signed, false);
    assert.equal(manifest.signingByPlatform?.linux?.attested, false);
    assert.ok("fased-app-macos.dmg" in manifest.assets);
    assert.ok("fased-app-windows-setup.exe" in manifest.assets);
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("assembleDualTrackRelease fails closed on mixed source commits", () => {
  const root = mkdtempSync(path.join(tmpdir(), "fased-assemble-bad-"));
  try {
    const { cliDir, desktopRoot, outDir } = createFixtureDirs(root, {
      badSource: true,
    });
    assert.throws(
      () => assembleDualTrackRelease({ cliDir, desktopRoot, outDir }),
      /Source commit mismatch/,
    );
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("assembleDualTrackRelease emits verifiable Ed25519 .sig included in SHA256SUMS and fails closed when requireSig lacks key", () => {
  const root = mkdtempSync(path.join(tmpdir(), "fased-assemble-sig-"));
  try {
    const { cliDir, desktopRoot, outDir } = createFixtureDirs(root, {
      signed: false,
    });
    assert.throws(
      () =>
        assembleDualTrackRelease({
          cliDir,
          desktopRoot,
          outDir,
          requireSig: true,
        }),
      /Manifest signature required/,
    );

    const { publicKey, privateKey } = generateKeyPairSync("ed25519");
    const privPem = privateKey.export({ format: "pem", type: "pkcs8" });
    const now = Math.floor(Date.now() / 1000);
    for (const expiresAt of [undefined, now - 1, now + 0.5]) {
      assert.throws(
        () =>
          assembleDualTrackRelease({
            cliDir,
            desktopRoot,
            outDir,
            signingKey: privPem,
            expiresAt,
          }),
        /FASED_MANIFEST_EXPIRES_AT/,
      );
    }
    const summary = assembleDualTrackRelease({
      cliDir,
      desktopRoot,
      outDir,
      expiresAt: now + 3600,
      signingKey: privPem,
      publicKeyHex: Buffer.from(
        publicKey.export({ format: "jwk" }).x,
        "base64url",
      ).toString("hex"),
      requireSig: true,
    });
    assert.equal(summary.manifestSigned, true);
    const manifestBytes = readFileSync(
      path.join(outDir, "desktop-release-manifest.json"),
    );
    const sigRaw = readFileSync(
      path.join(outDir, "desktop-release-manifest.json.sig"),
      "utf8",
    ).trim();
    const sigBuf = Buffer.from(sigRaw, "base64");
    assert.equal(cryptoVerify(null, manifestBytes, publicKey, sigBuf), true);
    const signedDoc = JSON.parse(manifestBytes);
    assert.equal(signedDoc.expiresAt, now + 3600);
    assert.ok(
      signedDoc.issuedAt >= now && signedDoc.issuedAt < signedDoc.expiresAt,
    );
    assert.equal("rpmSigner" in signedDoc.signingByPlatform.linux, false);
    for (const name of ["install.sh", "install.ps1"]) {
      const text = readFileSync(path.join(outDir, name), "utf8");
      assert.equal(sha256(text), signedDoc.assets[name].sha256);
      assert.ok(text.includes(String(signedDoc.issuedAt)));
      assert.ok(text.includes(String(signedDoc.expiresAt)));
      for (const [archive, asset] of Object.entries(signedDoc.assets)) {
        if (
          asset.kind !== "cli" ||
          (asset.os === "windows") !== name.endsWith("ps1") ||
          (asset.os === "darwin" && !archive.endsWith(".zip"))
        )
          continue;
        assert.ok(text.includes(asset.sha256), archive);
      }
    }
    const sums = readFileSync(path.join(outDir, "SHA256SUMS.txt"), "utf8");
    assert.ok(sums.includes("  desktop-release-manifest.json.sig\n"));
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});

test("assembly rejects missing targets, mismatched identity, untrusted signing keys and unsigned native packages", (t) => {
  const root = mkdtempSync(path.join(tmpdir(), "fased-inventory-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const { privateKey } = generateKeyPairSync("ed25519");
  const signingKey = privateKey.export({ format: "pem", type: "pkcs8" });
  for (const [name, options, file, mutate, pattern] of [
    [
      "missing target",
      {},
      "cli/desktop-release-manifest.json",
      (m) => delete m.assets["fased-app-windows-arm64.zip"],
      /missing.*windows-arm64/i,
    ],
    [
      "wrong build",
      { expectedSource: "b".repeat(40) },
      null,
      null,
      /source commit/i,
    ],
    [
      "wrong version",
      {},
      "desktop/windows-2025/native-package-result.json",
      (m) => (m.version = "4.5.6"),
      /version mismatch/i,
    ],
    [
      "untrusted key",
      {
        signingKey,
        expiresAt: Math.floor(Date.now() / 1000) + 3600,
        requireSig: true,
        publicKeyHex: "aa".repeat(32),
      },
      null,
      null,
      /public key/i,
    ],
    [
      "native signature required",
      { requireSigned: true },
      null,
      null,
      /native signing/i,
    ],
    [
      "unverified AppImage input",
      {},
      "desktop/ubuntu-24.04-arm/native-package-result.json",
      (m) =>
        (m.linuxPackages = { runtime: { asset: 42, sha256: "ab".repeat(32) } }),
      /AppImage runtime/i,
    ],
    [
      "missing installer",
      {},
      "desktop/windows-2025/native-package-result.json",
      (m) => (m.files = {}),
      /missing.*windows/i,
    ],
    [
      "wrong metadata",
      {},
      "cli/desktop-release-manifest.json",
      (m) => (m.assets["fased-app-linux-amd64.tar.gz"].os = "windows"),
      /target mismatch/i,
    ],
  ]) {
    const dirs = createFixtureDirs(path.join(root, name));
    if (file) {
      const p = path.join(root, name, file);
      const m = JSON.parse(readFileSync(p));
      mutate(m);
      writeFileSync(p, JSON.stringify(m));
    }
    assert.throws(
      () => assembleDualTrackRelease({ ...dirs, ...options }),
      pattern,
      name,
    );
  }
});
test("production packaging pins the desktop build and verifies the tag and provenance before publication", () => {
  const workflow = readFileSync(
    new URL("../.github/workflows/dual-track-package.yml", import.meta.url),
    "utf8",
  );
  const desk = readFileSync(
    new URL("./build-desktop.mjs", import.meta.url),
    "utf8",
  );
  assert.match(workflow, /smoke-dual-track-installers\.mjs --require-desktop/);
  assert.ok(
    desk.includes("fased_release") && desk.includes("FasedReleaseBuild=true"),
  );
  assert.ok(
    workflow.includes("gh attestation verify") &&
      workflow.includes("--source-digest"),
  );
  // Signed assembly renders new installer bytes after the CLI build.
  const finalAttestation = workflow
    .split(/^      - /m)
    .find(
      (step) =>
        step.includes("uses: actions/attest@") &&
        step.includes(".evidence/dual-track-release/SHA256SUMS.txt"),
    );
  for (const entry of [
    "install.sh",
    "install.ps1",
    "fased-desktop-linux-amd64.tar.gz",
  ]) {
    assert.ok(
      finalAttestation?.includes(`.evidence/dual-track-release/${entry}\n`),
      `Missing final installer attestation for ${entry}`,
    );
  }
  assert.ok(
    workflow.includes(
      "inputs.publish_prerelease == true && inputs.require_signed == true",
    ),
  );
  assert.ok(
    workflow.includes("node scripts/check-release-tag.mjs") &&
      workflow.includes("--verify-tag"),
  );
});

test("required signed assembly binds source, provenance and manifest before emitting release metadata", async (t) => {
  const root = mkdtempSync(path.join(tmpdir(), "fased-required-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const inputs = {
    ...createFixtureDirs(root, { signed: true }),
    requireSigned: true,
    provenanceVerified: true,
    expectedSource: "a".repeat(40),
  };
  for (const [label, override, reason] of [
    ["source", { expectedSource: "" }, /source commit/i],
    ["provenance", { provenanceVerified: false }, /provenance/i],
    ["manifest", {}, /signature required/i],
  ]) {
    await t.test(label, () => {
      const outDir = path.join(root, label);
      assert.throws(
        () => assembleDualTrackRelease({ ...inputs, ...override, outDir }),
        reason,
      );
      assert.equal(
        existsSync(path.join(outDir, "desktop-release-manifest.json")),
        false,
      );
    });
  }
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  const ready = {
    ...inputs,
    expiresAt: Math.floor(Date.now() / 1000) + 3600,
    signingKey: privateKey.export({ format: "pem", type: "pkcs8" }),
    publicKeyHex: Buffer.from(
      publicKey.export({ format: "jwk" }).x,
      "base64url",
    ).toString("hex"),
  };
  assert.throws(() => assembleDualTrackRelease(ready), /RPM signing/i);
  assert.throws(
    () =>
      assembleDualTrackRelease({
        ...ready,
        rpmPrivateKey: "invalid",
        rpmFingerprint: "1234",
      }),
    /fingerprint/i,
  );
  assert.equal(
    existsSync(path.join(inputs.outDir, "desktop-release-manifest.json")),
    false,
  );
});

test(
  "RPM signatures bind both final packages before manifest signing",
  {
    skip:
      process.env.FASED_TEST_RPM_SIGNING !== "1" &&
      "requires isolated RPM and GnuPG tools",
  },
  (t) => {
    const root = mkdtempSync(path.join(tmpdir(), "rpm-test-"));
    const env = { ...process.env, GNUPGHOME: root, HOME: root };
    const run = (cmd, ...args) =>
      execFileSync(cmd, args, {
        env,
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
      });
    t.after(() => {
      try {
        run("gpgconf", "--kill", "gpg-agent");
      } finally {
        rmSync(root, { recursive: true, force: true });
      }
    });
    run(
      "gpg",
      "--batch",
      "--passphrase",
      "",
      "--quick-generate-key",
      "Fased fixture <test@example.invalid>",
      "rsa3072",
      "sign",
      "1d",
    );
    const rpmFingerprint = run(
      "gpg",
      "--with-colons",
      "--list-secret-keys",
    ).match(/^fpr:+(\w+):/m)[1];
    const rpmPrivateKey = run(
      "gpg",
      "--armor",
      "--export-secret-keys",
      rpmFingerprint,
    );
    const inputs = createFixtureDirs(root, { signed: true });
    const originals = new Map();
    for (const [arch, target, suffix] of [
      ["amd64", "x86_64", ""],
      ["arm64", "aarch64", "-arm"],
    ]) {
      const dir = path.join(inputs.desktopRoot, "ubuntu-24.04" + suffix);
      const name = "fased-app-linux-" + arch + ".rpm";
      const spec = path.join(root, "test.spec");
      writeFileSync(
        spec,
        "Name: fased-app\nVersion: 0.1.38\nRelease: 1\nSummary: Fixture\nLicense: MIT\n%description\nFixture\n%install\nmkdir -p %{buildroot}/opt\necho fixture > %{buildroot}/opt/fixture\n%files\n/opt/fixture\n",
      );
      run(
        "rpmbuild",
        "-bb",
        "--define",
        "_topdir " + root,
        "--target",
        target,
        spec,
      );
      const metaPath = path.join(dir, "native-package-result.json");
      const meta = JSON.parse(readFileSync(metaPath));
      const pkg = readFileSync(
        path.join(
          root,
          "RPMS",
          target,
          "fased-app-0.1.38-1." + target + ".rpm",
        ),
      );
      meta.files[name] = writeAsset(path.join(dir, "packages"), name, pkg);
      originals.set(name, [
        path.join(dir, "packages", name),
        meta.files[name].sha256,
      ]);
      writeFileSync(metaPath, JSON.stringify(meta));
    }
    const { privateKey, publicKey } = generateKeyPairSync("ed25519");
    const options = {
      ...inputs,
      requireSigned: true,
      provenanceVerified: true,
      expectedSource: "a".repeat(40),
      expiresAt: Math.floor(Date.now() / 1000) + 3600,
      signingKey: privateKey.export({ format: "pem", type: "pkcs8" }),
      publicKeyHex: Buffer.from(
        publicKey.export({ format: "jwk" }).x,
        "base64url",
      ).toString("hex"),
      rpmFingerprint,
      rpmPrivateKey,
    };
    assert.throws(
      () =>
        assembleDualTrackRelease({
          ...options,
          rpmFingerprint: "A".repeat(40),
        }),
      /fingerprint mismatch/,
    );
    const [arm] = originals.get("fased-app-linux-arm64.rpm");
    const [amd] = originals.get("fased-app-linux-amd64.rpm");
    const armBytes = readFileSync(arm);
    const metadata = path.join(
      path.dirname(arm),
      "..",
      "native-package-result.json",
    );
    const saved = readFileSync(metadata);
    const wrong = JSON.parse(saved);
    wrong.files[path.basename(arm)] = writeAsset(
      path.dirname(arm),
      path.basename(arm),
      readFileSync(amd),
    );
    writeFileSync(metadata, JSON.stringify(wrong));
    assert.throws(
      () => assembleDualTrackRelease(options),
      /RPM identity mismatch/,
    );
    writeFileSync(arm, armBytes);
    writeFileSync(metadata, saved);
    const result = assembleDualTrackRelease(options);
    assert.ok(result.manifestSigned && result.signed);
    keepLinuxCLI(inputs.cliDir);
    const linux = assembleDualTrackRelease({
      ...options,
      linuxOnly: true,
      outDir: path.join(root, "linux-only"),
    });
    assert.ok(linux.manifestSigned && linux.signed);
    const read = (name) => readFileSync(path.join(inputs.outDir, name));
    const manifest = JSON.parse(read("desktop-release-manifest.json"));
    const linuxOut = path.join(root, "linux-only");
    const inventory = JSON.parse(
      readFileSync(path.join(linuxOut, "desktop-release-manifest.json")),
    );
    assert.equal(Object.keys(inventory.assets).length, 7);
    // Simulate a publisher signing the wrong final RPM, with every outer
    // digest and the detached signature still consistent.
    const policy = {
      signer: options.publicKeyHex,
      reader: options.publicKeyHex,
      rpm: rpmFingerprint,
      revoked: [],
      revokedRpm: [],
    };
    const load = (name) => readFileSync(path.join(linuxOut, name));
    const doc = "desktop-release-manifest.json";
    const pkg = "fased-app-linux-amd64.rpm";
    const cert = "fased-rpm-signing-key.asc";
    function review(change = {}, extra = "") {
      const files = new Map(
        bootstrapFiles("linux-x64").map((name) => [name, load(name)]),
      );
      const meta = structuredClone(inventory);
      for (const [name, bytes] of Object.entries(change)) {
        files.set(name, bytes);
        Object.assign(meta.assets[name], {
          bytes: bytes.length,
          sha256: sha256(bytes),
        });
      }
      const raw = Object.keys(change).length
        ? Buffer.from(JSON.stringify(meta))
        : load(doc);
      const sig = Object.keys(change).length
        ? Buffer.from(
            signManifestBytes(raw, options.signingKey, options.publicKeyHex),
          )
        : load(doc + ".sig");
      const sums = Object.keys(change).length
        ? [...files, [doc, raw], [doc + ".sig", sig]]
            .map(([name, bytes]) => sha256(bytes) + "  " + name + "\n")
            .join("")
        : load("SHA256SUMS.txt").toString();
      verifyInventory(
        policy,
        options.expectedSource,
        "0.1.38",
        raw,
        Buffer.from(sig.toString().trim(), "base64"),
        sums + extra,
        files,
        Math.floor(Date.now() / 1000),
        "linux-x64",
      );
    }
    review();
    assert.throws(() => review({ [pkg]: readFileSync(amd) }), /RPM signature/);
    assert.throws(
      () => review({ [cert]: Buffer.from("unrelated") }),
      /RPM certificate/,
    );
    assert.throws(
      () => review({ [pkg]: read("fased-app-linux-arm64.rpm") }),
      /RPM identity/,
    );
    assert.throws(
      () => review({}, "a".repeat(64) + "  unrelated\n"),
      /checksum inventory/,
    );

    assert.ok(
      Object.values(inventory.assets).every(
        (a) =>
          ["linux", "all"].includes(a.os) && ["amd64", "all"].includes(a.arch),
      ),
    );
    assert.ok(!existsSync(path.join(linuxOut, "install.ps1")));
    const shell = readFileSync(path.join(linuxOut, "install.sh"), "utf8");
    for (const [name, entry] of Object.entries(manifest.assets)) {
      if (entry.kind === "cli")
        assert.equal(
          shell.includes(entry.sha256),
          name === "fased-app-linux-amd64.tar.gz",
          name,
        );
    }
    assert.equal(manifest.signingByPlatform.linux.rpmSigner, rpmFingerprint);
    assert.equal(
      manifest.assets["fased-rpm-signing-key.asc"].sha256,
      sha256(read("fased-rpm-signing-key.asc")),
    );
    for (const [name, [src, hash]] of originals) {
      assert.equal(sha256(readFileSync(src)), hash);
      assert.notEqual(sha256(read(name)), hash);
      assert.equal(manifest.assets[name].sha256, sha256(read(name)));
      assert.equal(manifest.assets[name].bytes, read(name).length);
    }
  },
);

test("Linux x64 scope excludes other platforms and still requires signing and provenance", (t) => {
  const root = mkdtempSync(path.join(tmpdir(), "linux-assembly-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const options = {
    ...createFixtureDirs(root),
    linuxOnly: true,
    expectedSource: "a".repeat(40),
  };
  keepLinuxCLI(options.cliDir);
  assert.throws(() => assembleDualTrackRelease(options), /requires signed/);
  assert.throws(
    () => assembleDualTrackRelease({ ...options, linuxOnly: false }),
    /Missing CLI target/,
  );
  assert.throws(
    () => assembleDualTrackRelease({ ...options, requireSigned: true }),
    /provenance/,
  );
  assert.throws(
    () =>
      assembleDualTrackRelease({
        ...options,
        requireSigned: true,
        provenanceVerified: true,
      }),
    /signature required/,
  );
});

test("Linux portable desktop cannot be replaced by the CLI archive", (t) => {
  const root = mkdtempSync(path.join(tmpdir(), "linux-portable-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const options = createFixtureDirs(root);
  keepLinuxCLI(options.cliDir);
  const file = path.join(
    options.desktopRoot,
    "ubuntu-24.04",
    "native-package-result.json",
  );
  const meta = JSON.parse(readFileSync(file));
  delete meta.files["fased-app-linux-amd64.tar.gz"];
  writeFileSync(file, JSON.stringify(meta));
  assert.throws(
    () =>
      assembleDualTrackRelease({
        ...options,
        linuxOnly: true,
        requireSigned: true,
        expectedSource: "a".repeat(40),
      }),
    /linux amd64 \.tar\.gz installer/,
  );
});

test("Linux portable bootstrap selects the final desktop name", () => {
  assert.deepEqual(bootstrapFiles("portable"), [
    "fased-desktop-linux-amd64.tar.gz",
  ]);
  assert.throws(() => bootstrapFiles("unknown"), /Expected/);
});
