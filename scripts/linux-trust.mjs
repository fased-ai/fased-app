// Use from a trusted checkout, never from the downloaded release directory.
import { execFileSync } from "node:child_process";
import { createHash, createPublicKey, randomBytes, verify } from "node:crypto";
import { tmpdir } from "node:os";
import {
  mkdtempSync,
  mkdirSync,
  rmSync,
  writeFileSync,
  readFileSync,
  lstatSync,
  readdirSync,
} from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { signManifestBytes } from "./assemble-dual-track-release.mjs";
const repo = "fased-ai/fased-app";
function requireThat(ok, reason) {
  if (!ok) throw Error(reason);
}
export function admit(policy, pin) {
  const { signer, reader, revoked, rpm, revokedRpm } = policy;
  requireThat(
    Array.isArray(revoked) &&
      Array.isArray(revokedRpm) &&
      [signer, reader, ...revoked].every(
        (k) => typeof k === "string" && /^[0-9a-f]{64}$/.test(k),
      ),
    "Invalid key policy",
  );
  requireThat(
    pin === signer && !revoked.includes(signer) && !revoked.includes(reader),
    "Unapproved or revoked manifest identity",
  );
  requireThat(
    [...revokedRpm, ...(rpm === null ? [] : [rpm])].every(
      (k) => typeof k === "string" && /^[A-F0-9]{40}$/.test(k),
    ) && !revokedRpm.includes(rpm),
    "Invalid or revoked RPM identity",
  );
  return reader;
}
export function comparePolicy(before, after) {
  admit(before, before.signer);
  admit(after, after.signer);
  for (const key of [...before.revoked, before.signer, before.reader]) {
    if (
      before.revoked.includes(key) ||
      (key === before.signer && key !== after.signer) ||
      (key !== after.signer && key !== after.reader)
    )
      requireThat(after.revoked.includes(key), "Missing manifest revocation");
  }
  for (const key of [...before.revokedRpm, before.rpm]) {
    if (key && key !== after.rpm)
      requireThat(after.revokedRpm.includes(key), "Missing RPM revocation");
  }
}
export function prove(policy, pin, key, next) {
  const reader = admit(policy, pin);
  const challenge = Buffer.concat([
    Buffer.from("Fased signing readiness only\0"),
    randomBytes(32),
  ]);
  signManifestBytes(challenge, key, pin);
  if (reader !== pin) signManifestBytes(challenge, next, reader);
}
export function verifyOrigin(records, run, sha256) {
  requireThat(
    /^[1-9]\d*\/attempts\/[1-9]\d*$/.test(run) &&
      /^[0-9a-f]{64}$/.test(sha256) &&
      records.some(
        (r) =>
          r.verificationResult.statement.predicate.runDetails.metadata
            .invocationId ===
            "https://github.com/" + repo + "/actions/runs/" + run &&
          r.verificationResult.statement.subject?.some(
            (s) => s.digest?.sha256 === sha256,
          ),
      ),
    "Unapproved packaging run",
  );
}
export function verifyInventory(
  policy,
  source,
  version,
  raw,
  signature,
  sums,
  files,
  now,
  target,
) {
  admit(policy, policy.signer);
  const key = createPublicKey({
    format: "jwk",
    key: {
      kty: "OKP",
      crv: "Ed25519",
      x: Buffer.from(policy.signer, "hex").toString("base64url"),
    },
  });
  requireThat(verify(null, raw, key, signature), "Invalid manifest signature");
  const m = JSON.parse(raw);
  requireThat(
    /^[0-9a-f]{40}$/.test(source) &&
      /^\d+\.\d+\.\d+$/.test(version) &&
      m.schemaVersion === 1 &&
      m.source === source &&
      m.version === version &&
      m.releaseTag === "v" + version,
    "Unexpected release identity",
  );
  requireThat(
    Number.isSafeInteger(m.issuedAt) &&
      Number.isSafeInteger(m.expiresAt) &&
      m.issuedAt > 0 &&
      m.issuedAt <= now &&
      now < m.expiresAt,
    "Inventory outside signed dates",
  );
  const linux = m.signingByPlatform.linux;
  requireThat(
    m.signed === true &&
      linux.attested === true &&
      policy.rpm &&
      linux.rpmSigner === policy.rpm,
    "Linux publisher mismatch",
  );
  const checks = new Map();
  for (const line of sums.trimEnd().split("\n")) {
    const match = /^([0-9a-f]{64})  (.+)$/.exec(line);
    requireThat(
      match && !checks.has(match[2]),
      "Invalid or duplicate checksum",
    );
    checks.set(match[2], match[1]);
  }
  if (target === "linux-x64") {
    const expected = bootstrapFiles(target);
    const doc = "desktop-release-manifest.json";
    const hash = (bytes) => createHash("sha256").update(bytes).digest("hex");
    requireThat(
      files.size === expected.length &&
        expected.every((name) => files.has(name)) &&
        Object.keys(m.assets).length === expected.length,
      "Unexpected Linux asset inventory",
    );
    requireThat(
      checks.size === files.size + 2 &&
        checks.get(doc) === hash(raw) &&
        checks.get(doc + ".sig") === hash(signature.toString("base64") + "\n"),
      "Unexpected checksum inventory",
    );
  }
  for (const [name, bytes] of files) {
    const asset = m.assets[name],
      digest = createHash("sha256").update(bytes).digest("hex");
    requireThat(
      asset?.url ===
        "https://github.com/" +
          repo +
          "/releases/download/v" +
          version +
          "/" +
          name &&
        asset.bytes === bytes.length &&
        asset.sha256 === digest &&
        checks.get(name) === digest,
      "Asset mismatch: " + name,
    );
  }
  if (target === "linux-x64") verifyFinalRPM(files, policy.rpm, version);
}

// Verify the actual attested bytes again with no signing credentials or
// ambient trusted RPM keys. Never install a package or run its scripts.
function verifyFinalRPM(files, fingerprint, version) {
  const home = mkdtempSync(join(tmpdir(), "fased-final-rpm-"));
  try {
    const cert = join(home, "publisher.asc"),
      pkg = join(home, "candidate.rpm"),
      db = join(home, "rpmdb");
    mkdirSync(db);
    writeFileSync(cert, files.get("fased-rpm-signing-key.asc"));
    writeFileSync(pkg, files.get("fased-app-linux-amd64.rpm"));
    function run(label, tool, args) {
      try {
        return execFileSync(tool, args, {
          encoding: "utf8",
          timeout: 60000,
          stdio: ["ignore", "pipe", "pipe"],
          env: {
            HOME: home,
            GNUPGHOME: home,
            LC_ALL: "C",
            PATH: "/usr/bin:/bin",
          },
        });
      } catch {
        throw Error("Cannot verify RPM " + label);
      }
    }
    const keys = run("certificate", "gpg", [
      "--batch",
      "--no-options",
      "--with-colons",
      "--show-keys",
      cert,
    ]);
    requireThat(
      keys.match(/^pub:/gm)?.length === 1 &&
        !/^sec:/m.test(keys) &&
        keys.match(/^fpr:+([A-F0-9]+):/m)?.[1] === fingerprint,
      "RPM certificate mismatch",
    );
    run("certificate", "rpmkeys", ["--dbpath", db, "--import", cert]);
    const report = run("signature", "rpmkeys", [
      "--dbpath",
      db,
      "--define",
      "_pkgverify_level all",
      "--checksig",
      "--verbose",
      pkg,
    ]);
    requireThat(
      /^\s*(?:Header )?.*Signature.*:\s*OK\s*$/im.test(report),
      "Missing RPM signature",
    );
    const identity = run("identity", "rpm", [
      "--dbpath",
      db,
      "-qp",
      "--qf",
      "%{NAME} %{VERSION} %{ARCH}",
      pkg,
    ]);
    requireThat(
      identity === "fased-app " + version + " x86_64",
      "RPM identity mismatch",
    );
  } finally {
    rmSync(home, { recursive: true, force: true });
  }
}
export function bootstrapFiles(target) {
  const targets = {
    cli: ["install.sh", "fased-app-linux-amd64.tar.gz"],
    portable: ["fased-desktop-linux-amd64.tar.gz"],
    deb: ["fased-app-linux-amd64.deb"],
    rpm: ["fased-app-linux-amd64.rpm", "fased-rpm-signing-key.asc"],
    AppImage: ["fased-app-linux-amd64.AppImage"],
  };
  if (target === "linux-x64") return Object.values(targets).flat();
  requireThat(
    Object.hasOwn(targets, target),
    "Expected cli, portable, deb, rpm, AppImage or linux-x64",
  );
  return targets[target];
}
// No signed bridge exists from the published 0.7.6 reader.
export function recovery076(policy, fingerprint, version) {
  const old =
    "8cdea0eca3575cedc652dc4976c328abc84a261f9354db0a3470e81926a9d2ec";
  const reader = admit(policy, policy.signer);
  requireThat(
    version === "0.7.7" &&
      policy.revoked.includes(old) &&
      policy.rpm &&
      reader === policy.signer,
    "Expected the approved 0.7.7 recovery policy",
  );
  requireThat(
    createHash("sha256").update(Buffer.from(reader, "hex")).digest("hex") ===
      fingerprint,
    "Independent publisher fingerprint mismatch",
  );
}
function bootstrap(
  policy,
  [dir, source, version, run, target = "cli", ...extra],
) {
  requireThat(
    dir && /^[a-f0-9]{40}$/.test(source) && version && run && !extra.length,
    "Expected directory, reviewed commit, version and run/attempts/N",
  );
  const manifest = "desktop-release-manifest.json",
    files = new Map();
  const names = [
    manifest,
    manifest + ".sig",
    "SHA256SUMS.txt",
    ...bootstrapFiles(target),
  ];
  if (target === "linux-x64") {
    const entries = readdirSync(dir);
    requireThat(
      entries.length === names.length &&
        names.every((name) => entries.includes(name)),
      "Unexpected Linux candidate files",
    );
  }
  for (const name of names) {
    const path = join(dir, name);
    requireThat(!path.startsWith("-"), "Use an absolute directory path");
    requireThat(lstatSync(path).isFile(), "Expected regular file");
    const bytes = readFileSync(path);
    const records = JSON.parse(
      execFileSync(
        "gh",
        [
          "attestation",
          "verify",
          path,
          "--repo",
          repo,
          "--signer-workflow",
          repo + "/.github/workflows/dual-track-package.yml",
          "--deny-self-hosted-runners",
          "--source-ref",
          "refs/heads/main",
          "--source-digest",
          source,
          "--format",
          "json",
        ],
        { encoding: "utf8", maxBuffer: 8 * 1024 * 1024 },
      ),
    );
    verifyOrigin(
      records,
      run,
      createHash("sha256").update(bytes).digest("hex"),
    );
    requireThat(
      bytes.equals(readFileSync(path)),
      "File changed during verification",
    );
    files.set(name, bytes);
  }
  const raw = files.get(manifest),
    signature = Buffer.from(
      files
        .get(manifest + ".sig")
        .toString()
        .trim(),
      "base64",
    ),
    sums = files.get("SHA256SUMS.txt").toString();
  if (target === "linux-x64")
    requireThat(
      files
        .get(manifest + ".sig")
        .equals(Buffer.from(signature.toString("base64") + "\n")),
      "Unexpected signature encoding",
    );
  for (const name of [manifest, manifest + ".sig", "SHA256SUMS.txt"])
    files.delete(name);
  verifyInventory(
    policy,
    source,
    version,
    raw,
    signature,
    sums,
    files,
    Math.floor(Date.now() / 1000),
    target,
  );
  for (const [name, bytes] of files)
    console.log(createHash("sha256").update(bytes).digest("hex") + "  " + name);
  console.error("Linux x64 bootstrap verified. No downloaded code executed.");
}
if (
  process.argv[1] &&
  pathToFileURL(process.argv[1]).href === import.meta.url
) {
  const policy = JSON.parse(
    readFileSync(new URL("../release/trust.json", import.meta.url)),
  );
  const [mode, ...args] = process.argv.slice(2);
  const env = process.env,
    pin = env.FASED_MANIFEST_PUBKEY_HEX?.trim().toLowerCase();
  if (mode === "origin") {
    const [file, run] = args;
    requireThat(
      args.length === 2 && lstatSync(file).isFile(),
      "Expected a regular build input and run/attempts/N",
    );
    verifyOrigin(
      JSON.parse(readFileSync(0, "utf8")),
      run,
      createHash("sha256").update(readFileSync(file)).digest("hex"),
    );
  } else if (mode === "bootstrap") bootstrap(policy, args);
  else if (mode === "recover-076") {
    const [fingerprint, ...download] = args;
    recovery076(policy, fingerprint, download[2]);
    bootstrap(policy, download);
  } else if (mode === "compare") {
    comparePolicy(JSON.parse(readFileSync(0, "utf8")), policy);
  } else if (mode === "reader") console.log(admit(policy, pin));
  else if (mode === "prove") {
    try {
      prove(
        policy,
        pin,
        env.FASED_MANIFEST_ED25519_PRIVATE_KEY,
        env.FASED_NEXT_MANIFEST_ED25519_PRIVATE_KEY,
      );
      if (env.FASED_REQUIRE_SIGNED === "true")
        requireThat(
          policy.rpm &&
            policy.rpm === env.FASED_RPM_FINGERPRINT?.trim().toUpperCase(),
          "RPM identity missing or mismatched",
        );
    } catch {
      throw Error("Production signing identity check failed");
    }
    console.log("Configured signing identities match reviewed policy");
  } else
    throw Error(
      "Expected origin, bootstrap, recover-076, compare, reader or prove",
    );
}
