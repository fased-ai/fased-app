import { strict as assert } from "node:assert";
import { test } from "node:test";
import { classify, lanes, verifyGate } from "./ci-routing.mjs";

test("docs, RPC, UI and coupled changes select bounded coverage", () => {
  assert.equal(classify(["docs/install.md"]).core, false);
  assert.equal(
    classify(["LICENSE", "TRADEMARK.md", "COMMERCIAL.md", "CONTRIBUTING.md"])
      .scope,
    "none",
  );
  const rpc = classify([
    "internal/core/rpc_public.go",
    "internal/core/rpc_check_test.go",
  ]);
  assert.equal(rpc.scope, "rpc");
  assert.equal(rpc.core, true);
  assert.equal(classify(["web/src/pages/Wallets.tsx"]).scope, "ui");
  assert.equal(
    classify([
      "web/src/pages/Wallets.tsx",
      "internal/core/rpc_public.go",
      "web/tests/core-auth-owner.spec.ts",
    ]).scope,
    "full",
  );
  assert.equal(
    classify(["internal/core/rpc_public.go", "web/src/pages/Wallets.tsx"])
      .scope,
    "full",
  );
});

test("unknown, schema, custody, dependency and workflow paths fail conservative", () => {
  for (const paths of [
    [],
    ["internal/core/store.go"],
    ["internal/custody/service.go"],
    ["internal/venuecrypto/secp256k1.go"],
    ["scripts/ci-routing.mjs"],
    [".github/workflows/checks.yml"],
    ["go.sum"],
    ["moved/new.go"],
    ["strange\npath"],
  ]) {
    const p = classify(paths);
    assert.equal(p.scope, "full");
    for (const lane of lanes) assert.equal(p[lane], true);
  }
});

function result(plan) {
  const needs = {
    documentation: { result: "success" },
    classify: {
      result: "success",
      outputs: Object.fromEntries(
        Object.entries(plan).map(([k, v]) => [k, String(v)]),
      ),
    },
  };
  for (const [job, flag] of [
    ["core", "core"],
    ["browser", "core"],
  ])
    needs[job] = { result: plan[flag] ? "success" : "skipped" };
  needs["build-artifacts"] = {
    result: plan.core ? "success" : "skipped",
  };
  needs["core-scenarios"] = {
    result: plan.scope === "full" ? "success" : "skipped",
  };
  needs["core-packages"] = {
    result: plan.scope === "full" ? "success" : "skipped",
  };
  return needs;
}

test("core scenarios and packages are required only for full scope and cannot be omitted or skipped", () => {
  const full = result(classify([]));
  assert.doesNotThrow(() => verifyGate(full));
  for (const job of ["core-scenarios", "core-packages"]) {
    for (const state of [undefined, "skipped", "failure", "cancelled"]) {
      const needs = structuredClone(full);
      if (state === undefined) delete needs[job];
      else needs[job].result = state;
      assert.throws(
        () => verifyGate(needs),
        new RegExp(`required result missing: ${job}`),
      );
    }
  }
  for (const files of [
    ["docs/install.md"],
    ["web/src/pages/ChatWorkspace.tsx"],
    ["internal/core/rpc_check.go"],
  ]) {
    const needs = result(classify(files));
    assert.equal(needs["core-scenarios"].result, "skipped");
    assert.equal(needs["core-packages"].result, "skipped");
    assert.doesNotThrow(() => verifyGate(needs));
    needs["core-scenarios"].result = "success";
    assert.throws(
      () => verifyGate(needs),
      /required result missing: core-scenarios/,
    );
  }
});

test("aggregate accepts intentional skips only and rejects absent/failing gates", () => {
  for (const p of [
    classify(["docs/install.md"]),
    classify(["internal/core/rpc_check.go"]),
    classify([]),
  ]) {
    const good = result(p);
    verifyGate(good);
    for (const job of Object.keys(good))
      for (const status of ["failure", "cancelled"]) {
        const n = structuredClone(good);
        n[job].result = status;
        assert.throws(() => verifyGate(n));
      }
    const n = structuredClone(good);
    delete n.core;
    assert.throws(() => verifyGate(n));
  }
  const n = result(classify([]));
  n.core.result = "skipped";
  assert.throws(() => verifyGate(n));
  n.classify.outputs.core = "";
  assert.throws(() => verifyGate(n));
});

test("CLI routes cumulative changes and admits only an exact forward version change", async () => {
  const { chmodSync, mkdtempSync, mkdirSync, writeFileSync, rmSync } =
    await import("node:fs");
  const { resolve } = await import("node:path");
  const { execFileSync } = await import("node:child_process");
  mkdirSync(".evidence", { recursive: true });
  const dir = mkdtempSync(resolve(".evidence/routing-git-"));
  const script = resolve("scripts/ci-routing.mjs");
  const git = (...args) =>
    execFileSync("git", args, { cwd: dir, encoding: "utf8" }).trim();
  try {
    git("init", "-q");
    git("config", "user.name", "Fixture");
    git("config", "user.email", "fixture@example.invalid");
    writeFileSync(`${dir}/README.md`, "base\n");
    writeFileSync(`${dir}/.gitignore`, ".evidence/\n");
    mkdirSync(`${dir}/release`);
    const configPath = `${dir}/release/ubuntu.json`;
    const config = '{\n  "version": "0.5.0",\n  "target": "linux"\n}\n';
    writeFileSync(configPath, config);
    git("add", ".");
    git("commit", "-qm", "base");
    const base = git("rev-parse", "HEAD");
    mkdirSync(`${dir}/internal/core`, { recursive: true });
    writeFileSync(`${dir}/internal/core/rpc_check.go`, "fixture\n");
    git("add", ".");
    git("commit", "-qm", "rpc");
    writeFileSync(`${dir}/README.md`, "later docs\n");
    git("add", ".");
    git("commit", "-qm", "docs");
    const plan = (force = "false", baseRef = base) =>
      JSON.parse(
        execFileSync(process.execPath, [script, "plan"], {
          cwd: dir,
          encoding: "utf8",
          env: {
            ...process.env,
            GITHUB_OUTPUT: "",
            BASE_SHA: baseRef,
            HEAD_SHA: git("rev-parse", "HEAD"),
            FULL_RUN: force,
          },
        }),
      );
    assert.equal(plan().scope, "rpc");
    assert.equal(plan("true").scope, "full");
    git("mv", "internal/core/rpc_check.go", "unknown.go");
    git("commit", "-qm", "rename");
    assert.equal(plan().scope, "full");
    git("switch", "-q", "--detach", base);
    git("config", "core.fileMode", "true");
    writeFileSync(configPath, config.replace("0.5.0", "0.5.1"));
    git("add", ".");
    git("commit", "-qm", "version only");
    const version = git("rev-parse", "HEAD");
    const selected = plan();
    assert.equal(selected.scope, "version");
    for (const lane of lanes) assert.equal(selected[lane], false);
    verifyGate(result(selected));
    const invalid = result(selected);
    invalid.classify.outputs.core = "true";
    assert.throws(() => verifyGate(invalid), /invalid version-only selection/);
    invalid.classify.outputs.core = "false";
    invalid.classify.result = "failure";
    assert.throws(() => verifyGate(invalid), /classification must pass/);
    assert.equal(plan("true").scope, "full");

    for (const [name, text] of [
      ["rollback", config.replace("0.5.0", "0.4.9")],
      ["noncanonical version", config.replace("0.5.0", "0.5.01")],
      [
        "config drift",
        config.replace("0.5.0", "0.5.1").replace("linux", "other"),
      ],
      [
        "whitespace drift",
        config.replace("0.5.0", "0.5.1").replace('"target": ', '"target":  '),
      ],
    ]) {
      git("switch", "-q", "--detach", base);
      writeFileSync(configPath, text);
      git("add", ".");
      git("commit", "-qm", name);
      assert.equal(plan().scope, "full", name);
    }
    git("switch", "-q", "--detach", version);
    chmodSync(configPath, 0o755);
    git("add", "release/ubuntu.json");
    git("commit", "-qm", "mode change");
    assert.equal(plan().scope, "full");
    git("switch", "-q", "--detach", version);
    writeFileSync(`${dir}/README.md`, "mixed changes\n");
    git("add", ".");
    git("commit", "-qm", "mixed changes");
    assert.equal(plan().scope, "full");
    git("switch", "-q", "--detach", base);
    writeFileSync(`${dir}/README.md`, "advanced base\n");
    git("add", ".");
    git("commit", "-qm", "advanced base");
    const advanced = git("rev-parse", "HEAD");
    git("switch", "-q", "--detach", version);
    assert.equal(plan("false", advanced).scope, "full");
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test("documentation cannot be absent or skipped in the required aggregate", () => {
  const n = result(classify([]));
  delete n.documentation;
  assert.throws(() => verifyGate(n));
  n.documentation = { result: "skipped" };
  assert.throws(() => verifyGate(n));
});

test("agent and provider changes run bounded agent scope and fail conservative when mixed", () => {
  const agent = classify([
    "internal/core/agent_v2_engine.go",
    "web/src/pages/ChatWorkspace.tsx",
  ]);
  assert.equal(agent.scope, "agent");
  assert.equal(agent.core, true);
  assert.equal(
    classify([
      "internal/core/agent_v2_engine.go",
      "internal/custody/service.go",
    ]).scope,
    "full",
  );
});
