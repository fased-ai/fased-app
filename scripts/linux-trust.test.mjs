import test from "node:test";
import assert from "node:assert/strict";
import { generateKeyPairSync, sign, createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import {
  bootstrapFiles,
  admit,
  verifyInventory,
  prove,
  verifyOrigin,
} from "./linux-trust.mjs";

function identity() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  return {
    pub: Buffer.from(
      publicKey.export({ format: "jwk" }).x,
      "base64url",
    ).toString("hex"),
    key: privateKey.export({ format: "pem", type: "pkcs8" }),
  };
}
const a = identity(),
  b = identity(),
  rpm = "A".repeat(40);
const current = {
  signer: a.pub,
  reader: a.pub,
  revoked: [],
  rpm,
  revokedRpm: [],
};
test("transition requires both keys and retired identities cannot return", () => {
  const transition = { ...current, reader: b.pub };
  assert.equal(admit(transition, a.pub), b.pub);
  assert.throws(() => prove(transition, a.pub, a.key));
  assert.throws(() => prove(transition, a.pub, a.key, a.key));
  prove(transition, a.pub, a.key, b.key);
  const retired = {
    ...current,
    signer: b.pub,
    reader: b.pub,
    revoked: [a.pub],
  };
  prove(retired, b.pub, b.key);
  assert.throws(() => admit(retired, a.pub));
  assert.throws(() => admit({ ...retired, reader: a.pub }, b.pub));
  assert.throws(() => admit({ ...current, revokedRpm: [rpm] }, a.pub));
  assert.throws(() => prove(current, a.pub, b.key));
});
test("independent inventory verifies bytes, release, source, validity, pinned RPM key and run", () => {
  const source = "a".repeat(40),
    version = "0.7.7",
    tag = "v" + version,
    name = "install.sh",
    data = Buffer.from("test");
  const sha256 = createHash("sha256").update(data).digest("hex");
  const m = {
    schemaVersion: 1,
    version,
    source,
    releaseTag: tag,
    signed: true,
    issuedAt: 10,
    expiresAt: 20,
    signingByPlatform: { linux: { attested: true, rpmSigner: rpm } },
    assets: {
      [name]: {
        sha256,
        bytes: data.length,
        url:
          "https://github.com/fased-ai/fased-app/releases/download/" +
          tag +
          "/" +
          name,
      },
    },
  };
  function check({
    policy = current,
    body = m,
    key = a.key,
    now = 10,
    file = data,
    sums = sha256 + "  " + name,
  } = {}) {
    const raw = Buffer.from(JSON.stringify(body));
    verifyInventory(
      policy,
      source,
      version,
      raw,
      sign(null, raw, key),
      sums,
      new Map([[name, file]]),
      now,
    );
  }
  check();
  for (const arg of [
    { now: 9 },
    { now: 20 },
    { key: b.key },
    { body: { ...m, source: "b".repeat(40) } },
    { body: { ...m, signed: false } },
    { file: Buffer.from("fake") },
    { policy: { ...current, rpm: "B".repeat(40) } },
    { sums: "" },
    { policy: { ...current, revoked: [a.pub] } },
  ])
    assert.throws(() => check(arg));
  const proof = [
    {
      verificationResult: {
        statement: {
          predicate: {
            runDetails: {
              metadata: {
                invocationId:
                  "https://github.com/fased-ai/fased-app/actions/runs/45/attempts/2",
              },
            },
          },
        },
      },
    },
  ];
  const statement = proof[0].verificationResult.statement;
  statement.subject = [{ digest: { sha256 } }];
  verifyOrigin(proof, "45/attempts/2", sha256);
  assert.throws(() => verifyOrigin(proof, "45/attempts/1", sha256));
  const earlier = structuredClone(proof[0]);
  earlier.verificationResult.statement.predicate.runDetails.metadata.invocationId =
    "https://github.com/fased-ai/fased-app/actions/runs/45/attempts/1";
  statement.subject[0].digest.sha256 = "b".repeat(64);
  assert.throws(() =>
    verifyOrigin([...proof, earlier], "45/attempts/2", sha256),
  );
  assert.throws(() => verifyOrigin([], "45/attempts/2", sha256));
});

test("policy cannot drop a revocation or silently abandon a signing identity", async () => {
  const { comparePolicy } = await import("./linux-trust.mjs");
  const retired = {
    ...current,
    signer: b.pub,
    reader: b.pub,
    revoked: [a.pub],
  };
  comparePolicy(current, retired);
  assert.throws(() => comparePolicy(retired, { ...retired, revoked: [] }));
  assert.throws(() => comparePolicy(current, { ...retired, revoked: [] }));
  const newRPM = { ...current, rpm: "C".repeat(40) };
  assert.throws(() => comparePolicy(current, newRPM));
  comparePolicy(current, { ...newRPM, revokedRpm: [rpm] });
  assert.throws(() => comparePolicy({ ...current, reader: b.pub }, current));
});

test("0.7.6 manual recovery requires the independently confirmed successor and retirement", async () => {
  const { readFileSync } = await import("node:fs");
  const { recovery076 } = await import("./linux-trust.mjs");
  const live = JSON.parse(
    readFileSync(new URL("../release/trust.json", import.meta.url)),
  );
  const fingerprint = createHash("sha256")
    .update(Buffer.from(b.pub, "hex"))
    .digest("hex");
  const old =
    "8cdea0eca3575cedc652dc4976c328abc84a261f9354db0a3470e81926a9d2ec";
  assert.ok(live.revoked.includes(old));
  assert.throws(() => admit(live, old));
  const policy = { ...current, signer: b.pub, reader: b.pub, revoked: [old] };
  recovery076(policy, fingerprint, "0.7.7");
  for (const change of [
    { reader: old },
    { revoked: [] },
    { signer: old },
    { rpm: null },
  ])
    assert.throws(() =>
      recovery076({ ...policy, ...change }, fingerprint, "0.7.7"),
    );
  assert.throws(() => recovery076(policy, "0".repeat(64), "0.7.7"));
  assert.throws(() => recovery076(policy, fingerprint, "0.7.6"));
});

test("Linux candidate verifies the complete signed x64 inventory", () => {
  assert.deepEqual(
    bootstrapFiles("linux-x64").sort(),
    [
      "install.sh",
      "fased-app-linux-amd64.tar.gz",
      "fased-desktop-linux-amd64.tar.gz",
      "fased-app-linux-amd64.rpm",
      "fased-rpm-signing-key.asc",
      "fased-app-linux-amd64.deb",
      "fased-app-linux-amd64.AppImage",
    ].sort(),
  );
});
test("hosted packaging binds reviewed checkout and exact attempt before signing and upload", () => {
  const flow = readFileSync(
    new URL("../.github/workflows/dual-track-package.yml", import.meta.url),
    "utf8",
  );
  const [build, assembly] = flow.split("  assemble-release:");
  assert.match(build, /reviewed_tree:\s+description: [^\n]+\s+required: true/);
  assert.match(build, /git rev-parse HEAD\^\{tree\}/);
  for (const job of ["cli-archives", "desktop-installers"])
    assert.match(
      build.split("  " + job + ":")[1].split("    steps:")[0],
      /needs: reviewed-source/,
    );
  const before = assembly.split("Verify approved signing identities")[0];
  for (const arg of [
    "--source-digest",
    "--source-ref",
    "--deny-self-hosted-runners",
    "--format json",
    "linux-trust.mjs origin",
    "GITHUB_RUN_ID",
    "GITHUB_RUN_ATTEMPT",
  ])
    assert.ok(before.includes(arg), arg);
  const after = assembly
    .split("Attest final installers")[1]
    .split("uses: actions/upload-artifact")[0];
  for (const arg of [
    "linux-trust.mjs bootstrap",
    "linux-x64",
    "GITHUB_SHA",
    "GITHUB_RUN_ID",
    "GITHUB_RUN_ATTEMPT",
  ])
    assert.ok(after.includes(arg), arg);
});
