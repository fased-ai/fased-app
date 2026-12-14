import test from "node:test";
import assert from "node:assert/strict";
import {
  mkdtemp,
  mkdir,
  copyFile,
  writeFile,
  readFile,
  rm,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { spawnSync } from "node:child_process";

test("build-core builds fased-app with optional release version ldflags and rejects invalid flags", async () => {
  const dir = await mkdtemp(join(tmpdir(), "fased-core-build-"));
  try {
    for (const p of ["scripts", "bin"])
      await mkdir(join(dir, p), { recursive: true });
    await copyFile(
      new URL("./build-core.mjs", import.meta.url),
      join(dir, "scripts/build-core.mjs"),
    );
    await writeFile(
      join(dir, "bin/go"),
      '#!/bin/sh\nprintf "%s\\n" "$@" > "$ARGS_FILE"\nexit "${GO_RESULT:-0}"\n',
      { mode: 0o700 },
    );
    const env = {
      ...process.env,
      PATH: join(dir, "bin") + ":" + process.env.PATH,
      ARGS_FILE: join(dir, "args"),
    };

    const plain = spawnSync(process.execPath, ["scripts/build-core.mjs"], {
      cwd: dir,
      env,
      encoding: "utf8",
    });
    assert.equal(plain.status, 0, plain.stderr);
    const plainArgs = await readFile(join(dir, "args"), "utf8");
    assert.match(plainArgs, /\.\/cmd\/fased-app/);
    assert.ok(!plainArgs.includes("FasedReleaseBuild=true"));
    assert.ok(!plainArgs.includes("fased_release"));

    const release = spawnSync(
      process.execPath,
      ["scripts/build-core.mjs", "--version=0.6.0"],
      { cwd: dir, env, encoding: "utf8" },
    );
    assert.equal(release.status, 0, release.stderr);
    const relArgs = await readFile(join(dir, "args"), "utf8");
    assert.ok(relArgs.includes("-tags\nfased_release"));
    assert.ok(relArgs.includes("internal/core.Version=0.6.0"));
    assert.ok(relArgs.includes("internal/onchain.FasedReleaseBuild=true"));

    for (const bad of [
      ["--installer"],
      ["--version=bad"],
      ["--version=0.6.0", "--version=0.6.1"],
    ]) {
      const r = spawnSync(
        process.execPath,
        ["scripts/build-core.mjs", ...bad],
        { cwd: dir, env, encoding: "utf8" },
      );
      assert.notEqual(r.status, 0);
    }

    const pubHex = "A".repeat(64);
    const signedBuild = spawnSync(
      process.execPath,
      ["scripts/build-core.mjs", "--version=0.6.0"],
      {
        cwd: dir,
        env: { ...env, FASED_MANIFEST_PUBKEY_HEX: pubHex },
        encoding: "utf8",
      },
    );
    assert.equal(signedBuild.status, 0, signedBuild.stderr);
    const signedArgs = await readFile(join(dir, "args"), "utf8");
    assert.ok(
      signedArgs.includes(
        `internal/update.ManifestPubKeyHex=${"a".repeat(64)}`,
      ),
    );

    const badPub = spawnSync(process.execPath, ["scripts/build-core.mjs"], {
      cwd: dir,
      env: { ...env, FASED_MANIFEST_PUBKEY_HEX: "not-hex" },
      encoding: "utf8",
    });
    assert.notEqual(badPub.status, 0);

    const feeBuild = spawnSync(
      process.execPath,
      ["scripts/build-core.mjs", "--version=0.7.7"],
      {
        cwd: dir,
        env: {
          ...env,
          FASED_LIGHTER_INTEGRATOR_ACCOUNT_INDEX: "424242",
          FASED_LIGHTER_INTEGRATOR_TAKER_FEE: "300",
          FASED_LIGHTER_INTEGRATOR_MAKER_FEE: "100",
          FASED_HL_BUILDER_ADDRESS:
            "0xABCDEF0123456789ABCDEF0123456789ABCDEF01",
          FASED_NEAR_INTENTS_FEE_RECIPIENT:
            "0x226BCE46F56AA7AD74399555E987EC9B03057BF1",
        },
        encoding: "utf8",
      },
    );
    assert.equal(feeBuild.status, 0, feeBuild.stderr);
    const feeArgs = await readFile(join(dir, "args"), "utf8");
    assert.ok(
      feeArgs.includes(
        "internal/onchain.FasedLighterIntegratorAccountIndex=424242",
      ),
    );
    assert.ok(
      feeArgs.includes("internal/onchain.FasedLighterIntegratorTakerFee=300"),
    );
    assert.ok(
      feeArgs.includes("internal/onchain.FasedLighterIntegratorMakerFee=100"),
    );
    assert.ok(
      feeArgs.includes(
        "internal/onchain.FasedHyperliquidBuilderAddress=0xabcdef0123456789abcdef0123456789abcdef01",
      ),
    );
    assert.ok(
      feeArgs.includes(
        "internal/onchain.FasedNearIntentsFeeRecipient=0x226bce46f56aa7ad74399555e987ec9b03057bf1",
      ),
    );

    const badNearRecip = spawnSync(
      process.execPath,
      ["scripts/build-core.mjs", "--version=0.7.7"],
      {
        cwd: dir,
        env: { ...env, FASED_NEAR_INTENTS_FEE_RECIPIENT: "bad recipient!" },
        encoding: "utf8",
      },
    );
    assert.notEqual(badNearRecip.status, 0);

    const badLighterFee = spawnSync(
      process.execPath,
      ["scripts/build-core.mjs", "--version=0.7.7"],
      {
        cwd: dir,
        env: { ...env, FASED_LIGHTER_INTEGRATOR_TAKER_FEE: "5000" },
        encoding: "utf8",
      },
    );
    assert.notEqual(badLighterFee.status, 0);

    // Inside a git repository with a semver release tag, un-versioned dev builds
    // stamp <tag>-dev+<shortSha> without enabling release tags or flags.
    const gitEnv = {
      ...env,
      GIT_AUTHOR_NAME: "Fased Test",
      GIT_AUTHOR_EMAIL: "test@fased.local",
      GIT_COMMITTER_NAME: "Fased Test",
      GIT_COMMITTER_EMAIL: "test@fased.local",
    };
    const git = (...args) =>
      spawnSync("git", args, { cwd: dir, env: gitEnv, encoding: "utf8" });
    assert.equal(git("init", "-q").status, 0);
    await writeFile(join(dir, "README.md"), "dev stamp test\n");
    assert.equal(git("add", "README.md").status, 0);
    assert.equal(git("commit", "-q", "-m", "init").status, 0);
    assert.equal(git("tag", "v0.7.6").status, 0);
    const sha = git("rev-parse", "--short=7", "HEAD").stdout.trim();
    const devStamped = spawnSync(process.execPath, ["scripts/build-core.mjs"], {
      cwd: dir,
      env: gitEnv,
      encoding: "utf8",
    });
    assert.equal(devStamped.status, 0, devStamped.stderr);
    const devArgs = await readFile(join(dir, "args"), "utf8");
    assert.ok(
      devArgs.includes(`internal/core.Version=0.7.6-dev+${sha}`),
      devArgs,
    );
    assert.ok(!devArgs.includes("FasedReleaseBuild=true"));
    assert.ok(!devArgs.includes("fased_release"));
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
