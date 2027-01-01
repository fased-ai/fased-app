import { strict as assert } from "node:assert";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { classify, verifyGate } from "./ci-routing.mjs";

test("Native installed-provider compilation follows the real UI build", async () => {
  const workflow = await readFile(
    new URL("../.github/workflows/checks.yml", import.meta.url),
    "utf8",
  );
  const core = workflow.slice(
    workflow.indexOf("  core:\n"),
    workflow.indexOf("  core-scenarios:\n"),
  );
  const prepared = core.indexOf("- run: npm run check");
  const native = core.indexOf(
    "- name: Native protected provider credential runtime",
  );
  const pkg = JSON.parse(
    await readFile(new URL("../package.json", import.meta.url), "utf8"),
  );
  assert.match(pkg.scripts.check, /\bnpm run build\b/);
  assert.ok(
    prepared >= 0 && native > prepared,
    "generate the embedded dist before compiling core.test",
  );
  const harness = await readFile(
    new URL("./check-native-provider-secret.mjs", import.meta.url),
    "utf8",
  );
  assert.match(harness, /"\.\/internal\/core"/);
  assert.match(harness, /TestInstalledProviderFixtureNativeRuntime/);
});

test("full race groups retain every package and require parallel scenarios and package race coverage", async () => {
  const workflow = await readFile(
    new URL("../.github/workflows/checks.yml", import.meta.url),
    "utf8",
  );
  const buildArtifacts = workflow.slice(
    workflow.indexOf("  build-artifacts:\n"),
    workflow.indexOf("  core:\n"),
  );
  const core = workflow.slice(
    workflow.indexOf("  core:\n"),
    workflow.indexOf("  core-scenarios:\n"),
  );
  const scenarios = workflow.slice(
    workflow.indexOf("  core-scenarios:\n"),
    workflow.indexOf("  core-packages:\n"),
  );
  const corePackages = workflow.slice(
    workflow.indexOf("  core-packages:\n"),
    workflow.indexOf("  browser:\n"),
  );
  const retainedNative = await readFile(
    new URL("../.github/workflows/desktop-compatibility.yml", import.meta.url),
    "utf8",
  );
  assert.doesNotMatch(core, /GOOS=(?:windows|darwin)/);
  for (const [goos, arch] of [
    ["windows", "amd64"],
    ["darwin", "arm64"],
  ])
    assert.ok(
      retainedNative.includes(
        `GOOS=${goos} GOARCH=${arch} CGO_ENABLED=0 go build`,
      ),
    );
  assert.match(
    corePackages,
    /go list \.\/internal\/\.\.\. \.\/cmd\/fased-app \.\/cmd\/fased-package/,
  );
  assert.match(corePackages, /grep -vE '\/internal\/core\$'/);
  assert.match(corePackages, /go test -race "\$\{fased_other_packages\[@\]\}"/);
  assert.match(
    corePackages,
    /needs: \[classify, build-artifacts\]\n\s+if: needs\.classify\.outputs\.scope == 'full'/,
  );
  const skip = core.match(/go test -race \.\/internal\/core -skip '([^']+)'/);
  const run = scenarios.match(
    /go test -race \.\/internal\/core -run '([^']+)'/,
  );
  assert.ok(
    skip && run,
    "both complementary groups must run with race detection",
  );
  assert.equal(
    skip[1],
    run[1],
    "skip/run expressions must cover disjoint exhaustive groups",
  );
  assert.equal(run[1], "^Test(SwapRecovery|.*WEN)");
  assert.equal(
    workflow.split(
      "go test -race ./internal/core -run '^Test(SwapRecovery|.*WEN)'",
    ).length - 1,
    1,
    "the complementary partition must execute exactly once",
  );
  assert.doesNotMatch(
    core,
    /go test -race \.\/internal\/core -run '\^Test\(SwapRecovery/,
  );
  assert.doesNotMatch(
    workflow,
    /go test -race -p 1\b/,
    "bounded Go race suites must run parallel package tests",
  );
  assert.match(
    scenarios,
    /needs: \[classify, build-artifacts\]\n\s+if: needs\.classify\.outputs\.scope == 'full'/,
  );
  assert.match(scenarios, /runs-on: ubuntu-24\.04\n\s+timeout-minutes: 10/);
  for (const prerequisite of [
    "actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1",
    "actions/setup-node@8fccf151e3ba8038c300f83b40c8fd1e94f9c5ce",
    'node-version: "24"',
    "npm ci",
    "actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5",
    'go-version-file: ".go-version"',
    "npm run build",
    "npm run build:core",
    "name: ci-built-binaries",
  ])
    assert.ok(
      buildArtifacts.includes(prerequisite),
      `retain shared artifact prerequisite: ${prerequisite}`,
    );
  const aggregate = workflow.slice(workflow.indexOf("  prototype:\n"));
  assert.match(aggregate, /\n\s+build-artifacts,/);
  assert.match(aggregate, /\n\s+core-packages,/);
  assert.match(aggregate, /\n\s+core-scenarios,/);
  assert.match(core, /timeout-minutes: 20/);
  for (const [job, minutes] of Object.entries({
    documentation: 3,
    "build-artifacts": 8,
    core: 20,
    "core-packages": 10,
    "core-scenarios": 10,
    browser: 15,
  })) {
    const body = workflow.match(
      new RegExp(`^  ${job}:\\n[\\s\\S]*?(?=^  [a-z-]+:|$(?![\\s\\S]))`, "m"),
    )?.[0];
    assert.ok(body, `required job exists: ${job}`);
    assert.match(
      body,
      new RegExp(`timeout-minutes: ${minutes}(?:\\n|$)`),
      `fixed job budget: ${job}`,
    );
  }
  for (const path of [
    "cmd/fased-app/host.go",
    "internal/custody/service.go",
    ".github/workflows/checks.yml",
  ]) {
    const plan = classify([path]);
    assert.equal(plan.scope, "full");
    const needs = {
      documentation: { result: "success" },
      classify: {
        result: "success",
        outputs: Object.fromEntries(
          Object.entries(plan).map(([k, v]) => [k, String(v)]),
        ),
      },
    };
    for (const name of [
      "build-artifacts",
      "core",
      "core-packages",
      "core-scenarios",
      "browser",
    ])
      needs[name] = { result: "success" };
    assert.doesNotThrow(() => verifyGate(needs));
    needs["core-packages"].result = "skipped";
    assert.throws(
      () => verifyGate(needs),
      /required result missing: core-packages/,
    );
  }
});

test("browser coverage runs once for every selected core path without legacy signer binaries", async () => {
  const workflow = await readFile(
    new URL("../.github/workflows/checks.yml", import.meta.url),
    "utf8",
  );
  const browser = workflow
    .split("\n  browser:\n")[1]
    .split("\n  prototype:\n")[0];
  assert.equal(workflow.match(/run: npm run test:ui(?:\n|$)/g)?.length, 1);
  assert.match(browser, /matrix:\n\s+shard: \[1, 2\]/);
  assert.match(browser, /if: matrix\.shard == 1\n\s+run: npm run test:ui/);
  assert.match(browser, /needs.classify.outputs.core == 'true'/);
  assert.doesNotMatch(
    workflow,
    /fased-signer|wallet-owner\.test|FASED_WALLET_OWNER_BINARY/,
  );
  assert.ok(
    browser.indexOf("npx playwright install") <
      browser.indexOf("- name: Browser UI journey"),
  );
  for (const paths of [
    ["internal/core/onchain.go"],
    ["web/src/core.tsx"],
    ["internal/core/rpc_check.go"],
  ])
    assert.equal(classify(paths).core, true);
  assert.match(browser, /timeout-minutes: 15/);
  assert.ok(browser.includes("            .evidence/browser/\n"));
});

test("static vet, fuzz seed regression, and release assembler tests stay wired in CI", async () => {
  const checks = await readFile(
    new URL("../.github/workflows/checks.yml", import.meta.url),
    "utf8",
  );
  const desktop = await readFile(
    new URL("../.github/workflows/desktop-compatibility.yml", import.meta.url),
    "utf8",
  );
  const audit = await readFile(
    new URL("../.github/workflows/security-audit.yml", import.meta.url),
    "utf8",
  );
  const dependabot = await readFile(
    new URL("../.github/dependabot.yml", import.meta.url),
    "utf8",
  );
  assert.match(checks, /scripts\/assemble-dual-track-release\.test\.mjs/);
  assert.match(checks, /scripts\/check-release-tag\.test\.mjs/);
  assert.match(checks, /scripts\/check-signing-readiness\.test\.mjs/);
  assert.match(checks, /scripts\/signing-helpers\.test\.mjs/);
  assert.match(checks, /scripts\/build-core\.test\.mjs/);
  assert.match(checks, /- run: go vet \.\/\.\.\./);
  assert.match(checks, /- run: go -C desktop vet \.\/\.\.\./);
  assert.match(checks, /- run: go -C desktop test -race \.\/\.\.\./);
  assert.match(
    checks,
    /go test -run='\^Fuzz' \.\/internal\/core \.\/internal\/custody \.\/internal\/onchain \.\/internal\/auth \.\/internal\/decision \.\/internal\/marketdata \.\/internal\/mcpclient \.\/internal\/update \.\/internal\/worldintel \.\/internal\/automation \.\/internal\/telegram \.\/internal\/fasedscript \.\/internal\/quantlab \.\/internal\/desk \.\/internal\/hub \.\/internal\/tasks \.\/internal\/trade \.\/internal\/venuecrypto/,
  );
  assert.match(desktop, /- run: go -C desktop vet \.\/\.\.\./);
  assert.match(audit, /govulncheck/);
  assert.match(audit, /go test -list '\^Fuzz'/);
  assert.match(dependabot, /package-ecosystem: "gomod"/);
  assert.match(dependabot, /directory: "\/desktop"/);
  assert.match(dependabot, /package-ecosystem: "npm"/);
});

test("package, checks and native test jobs use the same exact Go patch", async () => {
  const read = (path) =>
    readFile(new URL("../" + path, import.meta.url), "utf8");
  const pin = (await read(".go-version")).trim();
  assert.match(pin, /^1\.26\.\d+$/);
  for (const name of [
    "checks",
    "dual-track-package",
    "desktop-compatibility",
    "multi-os-soak",
  ]) {
    const workflow = await read(".github/workflows/" + name + ".yml");
    const setups = workflow.split("uses: actions/setup-go@").slice(1);
    assert.ok(setups.length, name);
    for (const setup of setups) {
      const config = setup.split(/\n      - /)[0];
      assert.match(config, /go-version-file: "\.go-version"/, name);
      assert.doesNotMatch(config, /go-version:/, name);
    }
    assert.match(workflow, /^  GOTOOLCHAIN: local$/m, name);
  }
});
