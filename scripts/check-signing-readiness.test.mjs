import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import { readFileSync } from "node:fs";
import test from "node:test";
import assert from "node:assert/strict";
import { evaluateSigningSecrets } from "./check-signing-readiness.mjs";

test("evaluateSigningSecrets reports exact missing sets when empty", () => {
  const res = evaluateSigningSecrets([]);
  assert.equal(res.macosReady, false);
  assert.equal(res.windowsReady, false);
  assert.equal(res.allSignedReady, false);
  assert.deepEqual(res.missingWindows, [
    "WINDOWS_SIGN_CERT_PFX_BASE64",
    "WINDOWS_SIGN_CERT_PASSWORD",
  ]);
  assert.equal(res.missingMacos.length, 6);
});

test("hosted notarization needs credentials to populate a fresh keychain", () => {
  const keychainRes = evaluateSigningSecrets([
    "APPLE_CERT_P12_BASE64",
    "APPLE_CERT_PASSWORD",
    "APPLE_SIGNING_IDENTITY",
    "APPLE_NOTARY_KEYCHAIN_PROFILE",
  ]);
  assert.equal(keychainRes.macosReady, false);
  assert.equal(keychainRes.windowsReady, false);
  assert.equal(keychainRes.allSignedReady, false);

  const native = [
    "APPLE_CERT_P12_BASE64",
    "APPLE_CERT_PASSWORD",
    "APPLE_SIGNING_IDENTITY",
    "APPLE_ID",
    "APPLE_TEAM_ID",
    "APPLE_APP_PASSWORD",
    "WINDOWS_SIGN_CERT_PFX_BASE64",
    "WINDOWS_SIGN_CERT_PASSWORD",
  ];
  const keys = [
    "FASED_MANIFEST_PUBKEY_HEX",
    "FASED_MANIFEST_ED25519_PRIVATE_KEY",
  ];
  for (const provided of [[], [keys[0]], [keys[1]]]) {
    const status = evaluateSigningSecrets([...native, ...provided]);
    assert.equal(status.allSignedReady, false);
    assert.equal(status.manifestReady, false);
    assert.deepEqual(
      status.missingManifest,
      keys.filter((key) => !provided.includes(key)),
    );
  }
  const rpm = ["FASED_RPM_PRIVATE_KEY", "FASED_RPM_FINGERPRINT"];
  assert.equal(evaluateSigningSecrets(keys, rpm).linuxCredentialsPresent, true);
  const missing = evaluateSigningSecrets([...native, ...keys]);
  assert.equal(missing.allSignedReady, false);
  assert.deepEqual(missing.missingRpm, rpm);
  assert.equal(
    evaluateSigningSecrets([...native, ...keys], [rpm[0]]).rpmReady,
    false,
  );
  const fullRes = evaluateSigningSecrets(
    [...native, ...keys].map((name) => ({ name })),
    rpm,
  );
  assert.deepEqual(fullRes, {
    linuxCredentialsPresent: true,
    manifestReady: true,
    missingManifest: [],
    macosReady: true,
    windowsReady: true,
    allSignedReady: true,
    rpmReady: true,
    missingRpm: [],
    linuxDesktopSigned: false,
    linuxSigningNote:
      "RPM signing is separate from Linux artifact provenance. DEB and AppImage use attestations.",
    missingMacos: [],
    missingWindows: [],
  });
});

test("release-only secrets count for assembly but never for builds", () => {
  const pub = "FASED_MANIFEST_PUBKEY_HEX";
  const priv = "FASED_MANIFEST_ED25519_PRIVATE_KEY";
  const scoped = evaluateSigningSecrets(
    [pub],
    [
      { name: priv },
      "WINDOWS_SIGN_CERT_PFX_BASE64",
      "WINDOWS_SIGN_CERT_PASSWORD",
    ],
  );
  assert.equal(scoped.manifestReady, true);
  assert.equal(scoped.windowsReady, false);
  assert.deepEqual(evaluateSigningSecrets([], [pub, priv]).missingManifest, [
    pub,
  ]);
});

test("hosted packaging uses only credentials provisioned for its own platform", () => {
  const workflow = readFileSync(
    new URL("../.github/workflows/dual-track-package.yml", import.meta.url),
    "utf8",
  );
  assert.doesNotMatch(workflow, /FASED_NEAR_INTENTS_FEE_RECIPIENT/);
  assert.match(workflow, /assemble-release:[^]*?environment: release/);
  assert.doesNotMatch(
    workflow,
    /secrets\.APPLE_NOTARY_KEYCHAIN_PROFILE|secrets\.WINDOWS_SIGN_CERT_PFX_PATH/,
  );
  const env = workflow
    .split("- name: Build native installer packages")[1]
    .split("run: npm run package:native")[0];
  assert.doesNotMatch(
    env,
    /APPLE_CERT_PASSWORD|APPLE_APP_PASSWORD|PFX_BASE64|P12_BASE64/,
  );
  assert.match(env, /runner.os == 'macOS' && secrets.APPLE_SIGNING_IDENTITY/);
  assert.match(
    env,
    /runner.os == 'Windows' && secrets.WINDOWS_SIGN_CERT_PASSWORD/,
  );
});

test("RPM signing is confined to signed release assembly and final RPMs are attested", () => {
  const workflow = readFileSync(
    new URL("../.github/workflows/dual-track-package.yml", import.meta.url),
    "utf8",
  );
  const [build, release] = workflow.split("  assemble-release:");
  assert.doesNotMatch(build, /FASED_RPM_PRIVATE_KEY/);
  assert.match(
    release,
    /inputs.require_signed && secrets.FASED_RPM_PRIVATE_KEY/,
  );
  assert.match(
    release,
    /inputs.require_signed && secrets.FASED_RPM_FINGERPRINT/,
  );
  assert.ok(
    release.indexOf("gh attestation verify") <
      release.indexOf("secrets.FASED_RPM_PRIVATE_KEY"),
  );
  assert.match(release, /\.evidence\/dual-track-release\/\*\.rpm/);
});

test("Linux credential inventory checks only Linux names and never certifies signatures", () => {
  const names = [
    "FASED_MANIFEST_PUBKEY_HEX",
    "FASED_MANIFEST_ED25519_PRIVATE_KEY",
    "FASED_RPM_FINGERPRINT",
    "FASED_RPM_PRIVATE_KEY",
  ];
  const check = (keys, ...extra) =>
    spawnSync(
      process.execPath,
      [
        fileURLToPath(
          new URL("./check-signing-readiness.mjs", import.meta.url),
        ),
        "--json",
        "--secrets-json",
        JSON.stringify(keys),
        "--require-linux-credentials",
        ...extra,
      ],
      { encoding: "utf8" },
    );
  const complete = check(names);
  assert.equal(complete.status, 0, complete.stderr);
  const result = JSON.parse(complete.stdout);
  assert.equal(result.linuxDesktopSigned, false);
  assert.equal(result.allSignedReady, false);
  for (const key of names) {
    const missing = check(names.filter((k) => k !== key));
    assert.equal(missing.status, 1);
    assert.equal(JSON.parse(missing.stdout).linuxCredentialsPresent, false);
  }
  assert.equal(check(names, "--require-signed").status, 1);
});
