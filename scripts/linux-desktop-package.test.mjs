import assert from "node:assert/strict";
import { test } from "node:test";
import { execFileSync } from "node:child_process";
import {
  chmod,
  lstat,
  mkdir,
  mkdtemp,
  readFile,
  readlink,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import {
  buildLinuxDesktopPackages,
  commandExists,
  debianVersion,
  linuxArch,
  rpmArch,
  rpmVersion,
  stageLinuxAppDir,
  stageLinuxDebTree,
  stageLinuxRpmSpec,
} from "./linux-desktop-package.mjs";

async function makeFixturePayload(dir) {
  await mkdir(dir, { recursive: true });
  await writeFile(join(dir, "fased-app"), "#!/bin/sh\nexit 0\n", {
    mode: 0o700,
  });
  await writeFile(join(dir, "fased-desktop"), "#!/bin/sh\nexit 0\n", {
    mode: 0o700,
  });
  await writeFile(join(dir, "bundle.json"), '{"schema":1,"desktop":true}\n', {
    mode: 0o600,
  });
  await writeFile(join(dir, "LICENSE"), "FSAL-1.0\n", {
    mode: 0o600,
  });
}

test("linuxArch, rpmArch, debianVersion, and rpmVersion normalize platform identifiers safely", () => {
  assert.equal(linuxArch("x64"), "amd64");
  assert.equal(linuxArch("amd64"), "amd64");
  assert.equal(linuxArch("arm64"), "arm64");
  assert.equal(linuxArch("aarch64"), "arm64");
  assert.throws(() => linuxArch("ia32"), /Unsupported Linux architecture/);

  assert.equal(rpmArch("x64"), "x86_64");
  assert.equal(rpmArch("amd64"), "x86_64");
  assert.equal(rpmArch("arm64"), "aarch64");
  assert.throws(() => rpmArch("ia32"), /Unsupported Linux architecture/);

  assert.equal(debianVersion("0.1.34"), "0.1.34");
  assert.equal(debianVersion("v0.1.34-rc.1"), "0.1.34~rc.1");
  assert.equal(debianVersion("invalid"), "0.0.0~dev");
  assert.equal(rpmVersion("v0.7.1-rc.1"), "0.7.1~rc.1");
});

test("stageLinuxAppDir and stageLinuxDebTree create complete desktop bundles", async () => {
  const root = await mkdtemp(join(tmpdir(), "fased-linux-pkg-"));
  const mask = process.umask(0o077);
  try {
    const payload = join(root, "payload");
    const appDir = join(root, "AppDir");
    const debRoot = join(root, "deb");
    await makeFixturePayload(payload);

    await chmod(join(payload, "bundle.json"), 0o700);
    await stageLinuxAppDir({ payloadDir: payload, appDir });
    const appRunInfo = await stat(join(appDir, "AppRun"));
    assert.equal(appRunInfo.mode & 0o111, 0o111);
    const desktopText = await readFile(
      join(appDir, "fased-app.desktop"),
      "utf8",
    );
    assert.match(desktopText, /^Exec=fased-desktop$/m);
    assert.match(desktopText, /^Icon=fased-app$/m);
    assert.equal(
      (await stat(join(appDir, "usr/lib/fased-app/fased-desktop"))).mode &
        0o755,
      0o755,
    );
    assert.equal(
      (await stat(join(appDir, "usr/lib/fased-app/bundle.json"))).mode & 0o777,
      0o644,
    );
    assert.ok(
      (
        await stat(
          join(appDir, "usr/share/icons/hicolor/scalable/apps/fased-app.svg"),
        )
      ).isFile(),
    );

    if (commandExists("desktop-file-validate")) {
      execFileSync("desktop-file-validate", [
        resolve("packaging/linux/fased-app.desktop"),
      ]);
    }

    const deb = await stageLinuxDebTree({
      payloadDir: payload,
      debRoot,
      version: "v0.1.34-rc.1",
      arch: "x64",
    });
    for (const path of [
      join(appDir, "usr/lib"),
      join(debRoot, "DEBIAN"),
      join(debRoot, "opt/fased-app"),
      join(debRoot, "usr/share/icons/hicolor"),
    ]) {
      assert.equal((await stat(path)).mode & 0o777, 0o755, path);
    }
    assert.equal(
      (await stat(join(debRoot, "DEBIAN/control"))).mode & 0o777,
      0o644,
    );
    assert.equal(deb.debArch, "amd64");
    assert.equal(deb.debVer, "0.1.34~rc.1");
    assert.match(deb.control, /^Package: fased-app$/m);
    assert.match(deb.control, /^Architecture: amd64$/m);
    assert.match(deb.control, /^Depends: libwebkit2gtk-4\.1-0, .*bubblewrap/m);
    assert.equal(
      (await lstat(join(debRoot, "usr/bin/fased-app"))).isSymbolicLink(),
      true,
    );
    assert.equal(
      await readlink(join(debRoot, "usr/bin/fased-app")),
      "/opt/fased-app/fased-app",
    );
    assert.equal(
      await readlink(join(debRoot, "usr/bin/fased-desktop")),
      "/opt/fased-app/fased-desktop",
    );

    for (const [archInput, wantRpmArch] of [
      ["amd64", "x86_64"],
      ["arm64", "aarch64"],
    ]) {
      const rpmTopDir = join(root, `rpm-${wantRpmArch}`);
      const rpmStaged = await stageLinuxRpmSpec({
        payloadDir: payload,
        rpmTopDir,
        version: "v0.7.1-rc.1",
        arch: archInput,
      });
      assert.equal(rpmStaged.rpmArch, wantRpmArch);
      assert.equal(rpmStaged.rpmVer, "0.7.1~rc.1");
      assert.equal(
        (await stat(join(rpmTopDir, "SOURCES/payload"))).mode & 0o777,
        0o755,
      );
      const specText = await readFile(rpmStaged.specPath, "utf8");
      assert.match(specText, /^Name: fased-app$/m);
      assert.match(specText, /^Version: 0\.7\.1~rc\.1$/m);
      assert.match(
        specText,
        /^Requires: gtk3, webkit2gtk4\.1, xdg-utils, ca-certificates$/m,
      );
      assert.match(specText, /^AutoReqProv: no$/m);
      assert.doesNotMatch(specText, /^\/usr\/bin$/m);
    }
  } finally {
    process.umask(mask);
    await rm(root, { recursive: true, force: true });
  }
});

test("buildLinuxDesktopPackages honors tool availability and fails cleanly when forced without tools", async () => {
  const root = await mkdtemp(join(tmpdir(), "fased-linux-build-"));
  try {
    const payload = join(root, "payload");
    const out = join(root, "out");
    await makeFixturePayload(payload);
    await mkdir(out, { recursive: true });

    const res = await buildLinuxDesktopPackages({
      payloadDir: payload,
      outputDir: out,
      version: "0.1.34",
      arch: "amd64",
      requireTools: false,
    });
    assert.equal(res.arch, "amd64");
    if (res.appImage && commandExists("unsquashfs") && process.arch === "x64") {
      const image = join(out, res.appImage);
      const offset = execFileSync(image, ["--appimage-offset"], {
        encoding: "utf8",
      }).trim();
      const info = execFileSync("unsquashfs", ["-s", "-o", offset, image], {
        encoding: "utf8",
        env: { ...process.env, LC_ALL: "C" },
      });
      assert.doesNotMatch(info, /Number of xattr ids\s+[1-9]/);
    }
    if (commandExists("dpkg-deb")) {
      assert.equal(res.deb, "fased-app-linux-amd64.deb");
      const info = await stat(join(out, res.deb));
      assert.ok(info.size > 0);
    } else {
      assert.equal(res.deb, null);
    }
    if (commandExists("rpmbuild")) {
      assert.equal(res.rpm, "fased-app-linux-amd64.rpm");
      const info = await stat(join(out, res.rpm));
      assert.ok(info.size > 0);
    } else {
      assert.equal(res.rpm, null);
      assert.ok(res.skipped.includes("rpmbuild not installed"));
    }
    if (!commandExists("appimagetool") || !commandExists("rpmbuild")) {
      await assert.rejects(
        () =>
          buildLinuxDesktopPackages({
            payloadDir: payload,
            outputDir: out,
            version: "0.1.34",
            arch: "amd64",
            requireTools: true,
          }),
        /Missing required Linux packaging tools/,
      );
    }
  } finally {
    await rm(root, { recursive: true, force: true });
  }
});

test("AppImage packaging rejects a changed runtime before appimagetool runs", async () => {
  const { verifyAppImageRuntime } = await import("./linux-desktop-package.mjs");
  for (const arch of ["amd64", "arm64"]) {
    assert.throws(
      () => verifyAppImageRuntime(arch, Buffer.from("changed")),
      /runtime digest mismatch/i,
    );
  }
});

test(
  "RPM helper errors prevent accepting a package even on exit zero",
  {
    skip: process.platform !== "linux",
  },
  async () => {
    const root = await mkdtemp(join(tmpdir(), "fased-rpm-helper-"));
    const path = process.env.PATH;
    try {
      const payloadDir = join(root, "payload");
      await makeFixturePayload(payloadDir);
      await writeFile(join(root, "which"), '#!/bin/sh\n[ "$1" = rpmbuild ]\n', {
        mode: 0o700,
      });
      await writeFile(
        join(root, "rpmbuild"),
        [
          "#!/bin/sh",
          'out="${3#_topdir }/RPMS/$5"',
          '/bin/mkdir -p "$out"',
          'echo "error: Could not exec check-files" >&2',
          'echo incomplete > "$out/fixture.rpm"',
        ].join("\n"),
        { mode: 0o700 },
      );
      process.env.PATH = root;
      await assert.rejects(
        buildLinuxDesktopPackages({
          payloadDir,
          outputDir: root,
          arch: "amd64",
          requireTools: false,
        }),
        /rpmbuild.*check-files/i,
      );
      await assert.rejects(stat(join(root, "fased-app-linux-amd64.rpm")), {
        code: "ENOENT",
      });
    } finally {
      process.env.PATH = path;
      await rm(root, { recursive: true, force: true });
    }
  },
);

test(
  "Linux RPM rebuilds match the declared source epoch and bytes",
  {
    skip: !commandExists("rpmbuild") || !commandExists("rpm"),
  },
  async (t) => {
    const root = await mkdtemp(join(tmpdir(), "fased-rpm-rebuild-"));
    const previous = process.env.SOURCE_DATE_EPOCH;
    t.after(async () => {
      if (previous === undefined) delete process.env.SOURCE_DATE_EPOCH;
      else process.env.SOURCE_DATE_EPOCH = previous;
      await rm(root, { recursive: true, force: true });
    });
    process.env.SOURCE_DATE_EPOCH = "1735689600";
    const payloadDir = join(root, "payload");
    await makeFixturePayload(payloadDir);
    const builds = [];
    for (const name of ["first", "second"]) {
      const outputDir = join(root, name);
      await mkdir(outputDir);
      const result = await buildLinuxDesktopPackages({
        payloadDir,
        outputDir,
        version: "0.7.7",
        arch: "amd64",
        requireTools: false,
      });
      const rpm = join(outputDir, result.rpm);
      const query = (format) =>
        execFileSync("rpm", ["-qp", "--qf", format, rpm], { encoding: "utf8" });
      assert.equal(query("%{BUILDTIME}"), process.env.SOURCE_DATE_EPOCH);
      assert.equal(query("%{BUILDHOST}"), "localhost");
      assert.ok(
        query("[%{FILEMTIMES}\\n]")
          .trim()
          .split("\n")
          .every((stamp) => stamp === process.env.SOURCE_DATE_EPOCH),
      );
      builds.push(await readFile(rpm));
    }
    assert.ok(
      builds[0].equals(builds[1]),
      "unsigned RPM bytes changed between rebuilds",
    );
  },
);
