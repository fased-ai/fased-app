import test from "node:test";
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import {
  LINUX_PLATFORM_FILES,
  buildBundleManifest,
  buildDesktopReleaseManifest,
} from "./build-dual-track-cli.mjs";
import {
  renderDualTrackCliEntry,
  renderWindowsEntry,
} from "./render-install-entry.mjs";

const sha256 = (buf) => createHash("sha256").update(buf).digest("hex");

// This CI job runs before Go setup. Read both forms of go.mod require.
function directGoPins(text) {
  const pins = [];
  let block = false;
  for (const line of text.split("\n")) {
    const [directive, comment] = line.split("//");
    const fields = directive.trim().split(/\s+/);
    if (fields[0] === ")") block = false;
    if (!block && fields.shift() !== "require") continue;
    if (fields[0] === "(") block = true;
    else if (fields.length === 2 && !/^indirect\b/.test(comment?.trim() ?? ""))
      pins.push(fields);
  }
  return pins;
}

test("notice inventory reads standalone and grouped direct Go pins", () => {
  const mod = `require example.org/one v1.0.0
require (
  example.org/two v2.0.0 // pinned
  example.org/three v1.0.0 // indirect
)
exclude example.org/four v1.0.0`;
  assert.deepEqual(directGoPins(mod), [
    ["example.org/one", "v1.0.0"],
    ["example.org/two", "v2.0.0"],
  ]);
});

test("bundled NOTICE includes runtime license texts for the locked dependencies", () => {
  const notice = readFileSync("NOTICE", "utf8");
  const { packages } = JSON.parse(readFileSync("package-lock.json", "utf8"));
  for (const [path, pkg] of Object.entries(packages)) {
    if (
      !path ||
      pkg.dev ||
      ["node_modules/@types/react", "node_modules/csstype"].includes(path)
    )
      continue;
    const name = path.split("node_modules/").at(-1);
    const label = `npm ${name} ${pkg.version} LICENSE`;
    assert.ok(notice.includes(label), `Missing ${label}`);
  }
  for (const mod of ["go.mod", "desktop/go.mod"]) {
    for (const [name, version] of directGoPins(readFileSync(mod, "utf8"))) {
      if (name === "github.com/fased-ai/fased-app") continue;
      const label = `Go ${name} ${version} LICENSE`;
      assert.ok(notice.includes(label), `Missing ${label}`);
    }
  }
  assert.match(notice, /Copyright \(c\) 2019 TradingView/);
  assert.match(notice, /Copyright \(c\) Meta Platforms/);
  assert.match(notice, /END OF TERMS AND CONDITIONS/);
});

test("Linux AppArmor attribution separates the policy and application licenses", () => {
  const source = readFileSync(
    LINUX_PLATFORM_FILES["APPARMOR-SOURCE.md"],
    "utf8",
  );
  assert.match(source, /GPL-2\.0-or-later/);
  assert.match(source, /FSAL-1\.0/);
  assert.doesNotMatch(source, /PolyForm Perimeter/i);
});

test("buildBundleManifest emits valid Schema-1 bundle inventory per platform", () => {
  const linux = buildBundleManifest({
    platform: "linux",
    arch: "amd64",
    version: "0.1.37",
    source: "a".repeat(40),
    files: {
      "fased-app": { sha256: "b".repeat(64), bytes: 100 },
      LICENSE: { sha256: "d".repeat(64), bytes: 10 },
      NOTICE: { sha256: "e".repeat(64), bytes: 10 },
      "bwrap-userns-restrict": { sha256: "f".repeat(64), bytes: 10 },
      "APPARMOR-COPYING": { sha256: "1".repeat(64), bytes: 10 },
      "APPARMOR-COPYRIGHT": { sha256: "2".repeat(64), bytes: 10 },
      "APPARMOR-SOURCE.md": { sha256: "3".repeat(64), bytes: 10 },
    },
  });
  assert.equal(linux.schema, 1);
  assert.equal(linux.desktop, false);
  assert.equal(linux.unsignedEngineering, true);
  assert.equal(Object.keys(LINUX_PLATFORM_FILES).length, 4);
  for (const key of Object.keys(LINUX_PLATFORM_FILES)) {
    assert.ok(key in linux.files, `missing ${key}`);
  }
});

test("rendered install.ps1 pins desktop release URLs and SHA-256s for amd64 and arm64", () => {
  const template = readFileSync(
    new URL("../install.ps1", import.meta.url),
    "utf8",
  );
  const amd64Archive = Buffer.from("windows-amd64-zip-bytes");
  const arm64Archive = Buffer.from("windows-arm64-zip-bytes");
  const rendered = renderWindowsEntry(template, {
    version: "0.1.37",
    targets: [
      { arch: "amd64", archive: amd64Archive },
      { arch: "arm64", archive: arm64Archive },
    ],
  });
  assert.equal(/@[A-Z0-9_]+@/.test(rendered), false);
  assert.match(rendered, /\$EntryVersion = '0\.1\.37'/);
  assert.ok(
    rendered.includes(
      "https://github.com/fased-ai/fased-app/releases/download/v0.1.37/fased-app-windows-amd64.zip",
    ),
  );
  assert.ok(
    rendered.includes(
      "https://github.com/fased-ai/fased-app/releases/download/v0.1.37/fased-app-windows-arm64.zip",
    ),
  );
  assert.ok(rendered.includes(sha256(amd64Archive)));
  assert.ok(rendered.includes(sha256(arm64Archive)));
  assert.ok(
    rendered.includes("@(@($Local, $Server, $Connect) | Where-Object { $_ })"),
  );
  assert.ok(
    rendered.includes(
      "@(@($Open, $Start, $Stop, $Status, $Uninstall) | Where-Object { $_ })",
    ),
  );
  assert.match(rendered, /function Invoke-DetachedUninstall/);
  assert.match(
    rendered,
    /Invoke-DetachedUninstall -BinaryPath \$AppBin -Arguments @\('uninstall'\)/,
  );
  assert.match(rendered, /Remove-Item -LiteralPath \$stageDir -Recurse -Force/);
  assert.match(rendered, /\[switch\]\$Upgrade/);
  assert.match(rendered, /\$installArgs \+= '--upgrade'/);
});

test("rendered install.sh passes syntax checks, pins 4 Unix targets, and rejects tampering/bad options", () => {
  const template = readFileSync(
    new URL("../install.sh", import.meta.url),
    "utf8",
  );
  // Unstamped template must fail closed.
  const unstamped = spawnSync("bash", [
    "-c",
    template,
    "install.sh",
    "--local",
  ]);
  assert.equal(unstamped.status, 1);
  assert.match(unstamped.stderr.toString(), /No trusted installer release/);

  const samples = [
    { os: "darwin", arch: "arm64", archive: Buffer.from("darwin-arm64-zip") },
    { os: "darwin", arch: "amd64", archive: Buffer.from("darwin-amd64-zip") },
    { os: "linux", arch: "amd64", archive: Buffer.from("linux-amd64-tgz") },
    { os: "linux", arch: "arm64", archive: Buffer.from("linux-arm64-tgz") },
  ];
  const rendered = renderDualTrackCliEntry(template, {
    version: "0.1.37",
    targets: samples,
  });
  assert.equal(/@[A-Z0-9_]+@/.test(rendered), false);

  const dir = mkdtempSync(path.join(tmpdir(), "fased-cli-entry-"));
  try {
    const file = path.join(dir, "install.sh");
    writeFileSync(file, rendered);
    execFileSync("bash", ["-n", file]);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }

  for (const s of samples) {
    const ext = s.os === "darwin" ? "zip" : "tar.gz";
    assert.ok(
      rendered.includes(
        `https://github.com/fased-ai/fased-app/releases/download/v0.1.37/fased-app-${s.os}-${s.arch}.${ext}`,
      ),
    );
    assert.ok(rendered.includes(sha256(s.archive)));
  }

  for (const flag of ["--url", "--insecure", "--skip-verify"]) {
    const r = spawnSync("bash", ["-c", rendered, "install.sh", flag]);
    assert.equal(r.status, 1);
  }
  const serverNoAuto = spawnSync("bash", [
    "-c",
    rendered,
    "install.sh",
    "--server",
    "--no-autostart",
  ]);
  assert.equal(serverNoAuto.status, 1);
  assert.match(serverNoAuto.stderr.toString(), /--no-autostart/);
  const statusNoAuto = spawnSync("bash", [
    "-c",
    rendered,
    "install.sh",
    "--local",
    "--status",
    "--no-autostart",
  ]);
  assert.equal(statusNoAuto.status, 1);

  const serverPrep = spawnSync("bash", [
    "-c",
    rendered,
    "install.sh",
    "--server",
    "--prepare-host",
  ]);
  assert.equal(serverPrep.status, 1);
  assert.match(serverPrep.stderr.toString(), /--prepare-host/);

  const statusPrep = spawnSync("bash", [
    "-c",
    rendered,
    "install.sh",
    "--local",
    "--status",
    "--prepare-host",
  ]);
  assert.equal(statusPrep.status, 1);

  const connectUpgrade = spawnSync("bash", [
    "-c",
    rendered,
    "install.sh",
    "--connect",
    "--upgrade",
  ]);
  assert.equal(connectUpgrade.status, 1);
  assert.match(connectUpgrade.stderr.toString(), /--upgrade/);

  const statusUpgrade = spawnSync("bash", [
    "-c",
    rendered,
    "install.sh",
    "--local",
    "--status",
    "--upgrade",
  ]);
  assert.equal(statusUpgrade.status, 1);
  assert.match(rendered, /local_args\+=\(--upgrade\)/);
});

test("buildDesktopReleaseManifest matches update.ParseDesktopManifest structure", () => {
  const manifest = buildDesktopReleaseManifest({
    version: "0.1.37",
    releaseTag: "v0.1.37",
    source: "a".repeat(40),
    signed: false,
    assets: {
      "install.ps1": {
        sha256: "b".repeat(64),
        bytes: 8192,
        os: "windows",
        arch: "all",
        kind: "installer",
      },
      "install.sh": {
        sha256: "c".repeat(64),
        bytes: 6144,
        os: "all",
        arch: "all",
        kind: "installer",
      },
    },
  });
  assert.equal(manifest.schemaVersion, 1);
  assert.equal(manifest.releaseTag, "v0.1.37");
  assert.equal(
    manifest.assets["install.sh"].url,
    "https://github.com/fased-ai/fased-app/releases/download/v0.1.37/install.sh",
  );
  const legacyManifest = buildDesktopReleaseManifest({
    version: "0.1.37",
    releaseTag: "v0.1.37-desktop",
    source: "a".repeat(40),
    signed: false,
    assets: {},
  });
  assert.equal(legacyManifest.releaseTag, "v0.1.37-desktop");
});

test("build-dual-track-cli compiles official CLI binaries with -tags fased_release", () => {
  const src = readFileSync(
    new URL("./build-dual-track-cli.mjs", import.meta.url),
    "utf8",
  );
  assert.match(src, /"-tags",\s*"fased_release"/);
});
