import test from "node:test";
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import {
  DEFAULT_SOAK_DISTROS,
  buildInstallGateProbeScript,
  parseSoakArgs,
  resolveSoakImageRef,
} from "./soak-multi-os.mjs";
import { renderDualTrackCliEntry } from "./render-install-entry.mjs";

test("DEFAULT_SOAK_DISTROS covers latest Debian, Fedora, Ubuntu, Rocky, and AlmaLinux", () => {
  for (const distro of [
    "debian:12",
    "debian:13",
    "fedora:43",
    "fedora:44",
    "fedora:45",
    "ubuntu:24.04",
    "ubuntu:26.04",
    "ubuntu:26.10",
    "almalinux:9",
    "almalinux:10",
    "rockylinux:9",
    "rockylinux:10",
  ]) {
    assert.ok(
      DEFAULT_SOAK_DISTROS.includes(distro),
      `missing expected soak distro: ${distro}`,
    );
  }
  assert.equal(
    resolveSoakImageRef("ubuntu:26.04"),
    "docker.io/library/ubuntu:26.04",
  );
  assert.equal(
    resolveSoakImageRef("rockylinux/rockylinux:10"),
    "rockylinux/rockylinux:10",
  );
});

test("parseSoakArgs validates flags and defaults cleanly", () => {
  const def = parseSoakArgs([]);
  assert.ok(["podman", "docker"].includes(def.runtime));
  assert.ok(["amd64", "arm64"].includes(def.arch));
  assert.deepEqual(def.distros, DEFAULT_SOAK_DISTROS);

  const custom = parseSoakArgs([
    "--runtime",
    "docker",
    "--arch",
    "arm64",
    "--distros",
    "debian:12,fedora:43",
    "--output",
    "./out.json",
    "--timeout-ms",
    "45000",
  ]);
  assert.equal(custom.runtime, "docker");
  assert.equal(custom.arch, "arm64");
  assert.deepEqual(custom.distros, ["debian:12", "fedora:43"]);
  assert.equal(custom.output, path.resolve("./out.json"));
  assert.equal(custom.timeoutMs, 45000);

  assert.throws(
    () => parseSoakArgs(["--runtime", "lxc"]),
    /Unsupported container runtime/,
  );
  assert.throws(
    () => parseSoakArgs(["--arch", "s390x"]),
    /Unsupported soak architecture/,
  );
  assert.throws(
    () => parseSoakArgs(["--timeout-ms", "100"]),
    /Invalid --timeout-ms/,
  );
});

test("buildInstallGateProbeScript validates unified rendered install.sh syntax", () => {
  const tpl = readFileSync(path.resolve("install.sh"), "utf8");
  for (const arch of ["amd64", "arm64"]) {
    const rendered = renderDualTrackCliEntry(tpl, {
      version: "0.6.0",
      targets: [{ os: "linux", arch, archive: Buffer.from("archive-bytes") }],
    });
    const probe = buildInstallGateProbeScript(rendered);
    assert.match(probe, /INSTALL_GATE_PASS:/);
    execFileSync("bash", ["-n"], { input: probe, encoding: "utf8" });
    execFileSync("bash", ["-n"], { input: rendered, encoding: "utf8" });
  }
});
