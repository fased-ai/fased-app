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
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
