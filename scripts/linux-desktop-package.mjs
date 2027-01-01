import { createHash } from "node:crypto";
import { execFileSync, spawnSync } from "node:child_process";
import {
  chmod,
  copyFile,
  lstat,
  mkdir,
  readdir,
  readFile,
  rm,
  symlink,
  writeFile,
} from "node:fs/promises";
import { join, resolve } from "node:path";

// Pin the publisher's release asset IDs as well as the payloads. A moving
// "continuous" runtime would change the executable prefix of the AppImage.
export const appImageRuntimes = {
  amd64: {
    asset: 657374641,
    sha256: "617aa77314d57c8b8e4fae9c3f0b35af7b30d5529cb69e98f64f92510ed98a46",
  },
  arm64: {
    asset: 657373827,
    sha256: "9a72a744d221576c9347ec074243acc5c3c7568896b12714e0e82e9f0bf47900",
  },
};

export function verifyAppImageRuntime(arch, bytes) {
  const digest = createHash("sha256").update(bytes).digest("hex");
  if (appImageRuntimes[arch]?.sha256 !== digest)
    throw Error("AppImage runtime digest mismatch for " + arch);
  return digest;
}

const EXECUTABLE_FILES = new Set(["fased-app", "fased-desktop", "AppRun"]);

// Only normalize the generated package tree. Never follow the /usr/bin links
// into an existing installation or change the builder's process-wide umask.
async function setPackageModes(dir) {
  await chmod(dir, 0o755);
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) await setPackageModes(path);
    if (entry.isFile()) {
      await chmod(path, EXECUTABLE_FILES.has(entry.name) ? 0o755 : 0o644);
    }
  }
}

export function linuxArch(arch) {
  if (arch === "x64" || arch === "amd64") return "amd64";
  if (arch === "arm64" || arch === "aarch64") return "arm64";
  throw Error(`Unsupported Linux architecture: ${arch}`);
}

export function rpmArch(arch) {
  const norm = linuxArch(arch);
  return norm === "amd64" ? "x86_64" : "aarch64";
}

export function debianVersion(raw) {
  const normalized = String(raw || "")
    .trim()
    .replace(/^v/i, "")
    .replace(/[^A-Za-z0-9.+~-]/g, "~");
  const hyphenToTilde = normalized.replace(/-/g, "~");
  if (!/^[0-9][A-Za-z0-9.+~]*$/.test(hyphenToTilde)) {
    return "0.0.0~dev";
  }
  return hyphenToTilde;
}

export function rpmVersion(raw) {
  return debianVersion(raw);
}

export function commandExists(name) {
  try {
    execFileSync("which", [name], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

async function copyPayloadDir(srcDir, dstDir) {
  await mkdir(dstDir, { recursive: true, mode: 0o755 });
  for (const name of await readdir(srcDir)) {
    const src = join(srcDir, name);
    const dst = join(dstDir, name);
    const info = await lstat(src);
    if (!info.isFile()) continue;
    await copyFile(src, dst);
  }
}

export async function stageLinuxAppDir({
  payloadDir,
  appDir,
  desktopFile = resolve("packaging/linux/fased-app.desktop"),
  appRunFile = resolve("packaging/linux/AppRun"),
  iconFile = resolve("web/src/assets/fased-logo.svg"),
}) {
  const libDir = join(appDir, "usr", "lib", "fased-app");
  const appsDir = join(appDir, "usr", "share", "applications");
  const iconsDir = join(
    appDir,
    "usr",
    "share",
    "icons",
    "hicolor",
    "scalable",
    "apps",
  );
  await Promise.all([
    copyPayloadDir(payloadDir, libDir),
    mkdir(appsDir, { recursive: true, mode: 0o755 }),
    mkdir(iconsDir, { recursive: true, mode: 0o755 }),
  ]);
  await Promise.all([
    copyFile(desktopFile, join(appDir, "fased-app.desktop")),
    copyFile(desktopFile, join(appsDir, "fased-app.desktop")),
    copyFile(iconFile, join(appDir, "fased-app.svg")),
    copyFile(iconFile, join(appDir, ".DirIcon")),
    copyFile(iconFile, join(iconsDir, "fased-app.svg")),
    copyFile(appRunFile, join(appDir, "AppRun")),
  ]);
  await setPackageModes(appDir);
  return { appDir, libDir };
}

export async function stageLinuxDebTree({
  payloadDir,
  debRoot,
  version,
  arch,
  desktopFile = resolve("packaging/linux/fased-app.desktop"),
  iconFile = resolve("web/src/assets/fased-logo.svg"),
}) {
  const debArch = linuxArch(arch);
  const debVer = debianVersion(version);
  const optDir = join(debRoot, "opt", "fased-app");
  const binDir = join(debRoot, "usr", "bin");
  const appsDir = join(debRoot, "usr", "share", "applications");
  const iconsDir = join(
    debRoot,
    "usr",
    "share",
    "icons",
    "hicolor",
    "scalable",
    "apps",
  );
  const debianDir = join(debRoot, "DEBIAN");
  await Promise.all([
    copyPayloadDir(payloadDir, optDir),
    mkdir(binDir, { recursive: true, mode: 0o755 }),
    mkdir(appsDir, { recursive: true, mode: 0o755 }),
    mkdir(iconsDir, { recursive: true, mode: 0o755 }),
    mkdir(debianDir, { recursive: true, mode: 0o755 }),
  ]);
  await Promise.all([
    symlink("/opt/fased-app/fased-app", join(binDir, "fased-app")),
    symlink("/opt/fased-app/fased-desktop", join(binDir, "fased-desktop")),
    copyFile(desktopFile, join(appsDir, "fased-app.desktop")),
    copyFile(iconFile, join(iconsDir, "fased-app.svg")),
  ]);
  const control = [
    "Package: fased-app",
    `Version: ${debVer}`,
    "Section: utils",
    "Priority: optional",
    `Architecture: ${debArch}`,
    "Depends: libwebkit2gtk-4.1-0, libgtk-3-0t64 | libgtk-3-0, bubblewrap, xdg-utils, ca-certificates",
    "Maintainer: Fased AI <maintainers@fased.ai>",
    "Description: Self-hosted personal and financial AI agent",
    " Shared Fased Go core, isolated signer, and native desktop wrapper.",
    "",
  ].join("\n");
  await writeFile(join(debianDir, "control"), control, { mode: 0o644 });
  await setPackageModes(debRoot);
  return { debArch, debVer, control };
}

export async function stageLinuxRpmSpec({
  payloadDir,
  rpmTopDir,
  version,
  arch,
  desktopFile = resolve("packaging/linux/fased-app.desktop"),
  iconFile = resolve("web/src/assets/fased-logo.svg"),
}) {
  const targetArch = rpmArch(arch);
  const rpmVer = rpmVersion(version);
  const sourcesDir = join(rpmTopDir, "SOURCES");
  const specsDir = join(rpmTopDir, "SPECS");
  await Promise.all(
    ["BUILD", "BUILDROOT", "RPMS", "SOURCES", "SPECS", "SRPMS"].map((d) =>
      mkdir(join(rpmTopDir, d), { recursive: true, mode: 0o755 }),
    ),
  );
  await copyPayloadDir(payloadDir, join(sourcesDir, "payload"));
  await setPackageModes(join(sourcesDir, "payload"));
  await Promise.all([
    copyFile(desktopFile, join(sourcesDir, "fased-app.desktop")),
    copyFile(iconFile, join(sourcesDir, "fased-app.svg")),
  ]);
  const specPath = join(specsDir, "fased-app.spec");
  const spec = [
    "%global _enable_debug_package 0",
    "%global debug_package %{nil}",
    "%define __os_install_post %{nil}",
    "Name: fased-app",
    `Version: ${rpmVer}`,
    "Release: 1",
    "Summary: Self-hosted personal and financial AI agent",
    "License: LicenseRef-FSAL-1.0",
    "AutoReqProv: no",
    "Requires: gtk3, webkit2gtk4.1, xdg-utils, ca-certificates",
    "",
    "%description",
    "Shared Fased Go core, isolated signer, and native desktop wrapper.",
    "",
    "%install",
    "mkdir -p %{buildroot}/opt/fased-app %{buildroot}/usr/bin %{buildroot}/usr/share/applications %{buildroot}/usr/share/icons/hicolor/scalable/apps",
    "cp -a %{_sourcedir}/payload/. %{buildroot}/opt/fased-app/",
    "ln -s /opt/fased-app/fased-app %{buildroot}/usr/bin/fased-app",
    "ln -s /opt/fased-app/fased-desktop %{buildroot}/usr/bin/fased-desktop",
    "install -m 0644 %{_sourcedir}/fased-app.desktop %{buildroot}/usr/share/applications/fased-app.desktop",
    "install -m 0644 %{_sourcedir}/fased-app.svg %{buildroot}/usr/share/icons/hicolor/scalable/apps/fased-app.svg",
    "",
    "%files",
    "/opt/fased-app",
    "/usr/bin/fased-app",
    "/usr/bin/fased-desktop",
    "/usr/share/applications/fased-app.desktop",
    "/usr/share/icons/hicolor/scalable/apps/fased-app.svg",
    "",
  ].join("\n");
  await writeFile(specPath, spec, { mode: 0o644 });
  return { rpmArch: targetArch, rpmVer, specPath };
}

export async function buildLinuxDesktopPackages({
  payloadDir,
  outputDir,
  version = "0.0.0",
  arch = process.arch,
  desktopFile = resolve("packaging/linux/fased-app.desktop"),
  appRunFile = resolve("packaging/linux/AppRun"),
  iconFile = resolve("web/src/assets/fased-logo.svg"),
  requireTools = process.env.FASED_REQUIRE_LINUX_DESKTOP_PACKAGES === "1",
}) {
  const debArch = linuxArch(arch);
  const appImageArch = debArch === "amd64" ? "x86_64" : "aarch64";
  const hasDesktopValidate = commandExists("desktop-file-validate");
  const hasDpkgDeb = commandExists("dpkg-deb");
  const hasAppImageTool = commandExists("appimagetool");
  const hasRpmBuild = commandExists("rpmbuild");

  if (requireTools && (!hasDpkgDeb || !hasAppImageTool || !hasRpmBuild)) {
    throw Error(
      `Missing required Linux packaging tools: dpkg-deb=${hasDpkgDeb}, appimagetool=${hasAppImageTool}, rpmbuild=${hasRpmBuild}`,
    );
  }

  const workRoot = join(outputDir, `.linux-desktop-stage-${debArch}`);
  const result = {
    arch: debArch,
    desktopValidated: false,
    deb: null,
    rpm: null,
    appImage: null,
    skipped: [],
  };

  await rm(workRoot, { recursive: true, force: true });
  await mkdir(workRoot, { recursive: true, mode: 0o700 });
  try {
    const appDir = join(workRoot, "FasedApp.AppDir");
    await stageLinuxAppDir({
      payloadDir,
      appDir,
      desktopFile,
      appRunFile,
      iconFile,
    });
    if (hasDesktopValidate) {
      execFileSync(
        "desktop-file-validate",
        [join(appDir, "fased-app.desktop")],
        {
          stdio: "inherit",
        },
      );
      result.desktopValidated = true;
    }

    if (hasAppImageTool) {
      const appImageName = `fased-app-linux-${debArch}.AppImage`;
      const appImagePath = join(outputDir, appImageName);
      const runtimePath = join(workRoot, "runtime");
      const runtime = appImageRuntimes[debArch];
      const bytes = process.env.FASED_APPIMAGE_RUNTIME
        ? await readFile(process.env.FASED_APPIMAGE_RUNTIME)
        : execFileSync(
            "curl",
            [
              "--proto",
              "=https",
              "--proto-redir",
              "=https",
              "-fsSL",
              "--max-time",
              "60",
              "-H",
              "Accept: application/octet-stream",
              `https://api.github.com/repos/AppImage/type2-runtime/releases/assets/${runtime.asset}`,
            ],
            { maxBuffer: 4 * 1024 * 1024 },
          );
      result.runtime = {
        asset: runtime.asset,
        sha256: verifyAppImageRuntime(debArch, bytes),
      };
      await writeFile(runtimePath, bytes, { mode: 0o600 });
      execFileSync(
        "appimagetool",
        [
          "--runtime-file",
          runtimePath,
          // Host SELinux labels cannot be restored by an unprivileged user.
          "--mksquashfs-opt=-no-xattrs",
          appDir,
          appImagePath,
        ],
        {
          stdio: "inherit",
          env: {
            ...process.env,
            ARCH: appImageArch,
            APPIMAGE_EXTRACT_AND_RUN: "1",
          },
        },
      );
      result.appImage = appImageName;
    } else {
      result.skipped.push("appimagetool not installed");
    }

    const rawVersion =
      version ||
      JSON.parse(await readFile("package.json", "utf8")).version ||
      "0.0.0";

    if (hasDpkgDeb) {
      const debRoot = join(workRoot, "deb");
      await stageLinuxDebTree({
        payloadDir,
        debRoot,
        version: rawVersion,
        arch: debArch,
        desktopFile,
        iconFile,
      });
      const debName = `fased-app-linux-${debArch}.deb`;
      const debPath = join(outputDir, debName);
      execFileSync(
        "dpkg-deb",
        ["--build", "--root-owner-group", debRoot, debPath],
        {
          stdio: "inherit",
        },
      );
      result.deb = debName;
    } else {
      result.skipped.push("dpkg-deb not installed");
    }

    if (hasRpmBuild) {
      const rpmTopDir = join(workRoot, "rpm");
      const stagedRpm = await stageLinuxRpmSpec({
        payloadDir,
        rpmTopDir,
        version: rawVersion,
        arch: debArch,
        desktopFile,
        iconFile,
      });
      // Use the same fallback epoch as the CLI archive. Neither the build
      // host nor the wall clock should change the unsigned package digest.
      const epoch = process.env.SOURCE_DATE_EPOCH ?? "1704067200";
      if (!/^(0|[1-9]\d{0,9})$/.test(epoch) || Number(epoch) > 0xffffffff)
        throw new Error("Invalid RPM SOURCE_DATE_EPOCH");
      // Some RPM versions exit zero even when check-files fails to start.
      const build = spawnSync(
        "rpmbuild",
        [
          "-bb",
          "--define",
          `_topdir ${rpmTopDir}`,
          "--define",
          "_buildhost localhost",
          "--define",
          "use_source_date_epoch_as_buildtime 1",
          "--define",
          "clamp_mtime_to_source_date_epoch 1",
          "--define",
          "build_mtime_policy clamp_to_source_date_epoch",
          "--target",
          stagedRpm.rpmArch,
          stagedRpm.specPath,
        ],
        {
          env: { ...process.env, LC_ALL: "C", SOURCE_DATE_EPOCH: epoch },
          encoding: "utf8",
          stdio: ["ignore", "inherit", "pipe"],
        },
      );
      if (build.error) throw build.error;
      if (build.stderr) process.stderr.write(build.stderr);
      const diagnostic = build.stderr.match(/^error:.*$/m);
      if (build.status !== 0 || diagnostic) {
        throw Error(
          `rpmbuild failed: ${diagnostic?.[0] ?? build.signal ?? build.status}`,
        );
      }
      const rpmsDir = join(rpmTopDir, "RPMS", stagedRpm.rpmArch);
      const builtRpms = (await readdir(rpmsDir)).filter((f) =>
        f.endsWith(".rpm"),
      );
      if (builtRpms.length !== 1) {
        throw Error(
          `Expected 1 built RPM in ${rpmsDir}, found ${builtRpms.length}`,
        );
      }
      const rpmName = `fased-app-linux-${debArch}.rpm`;
      await copyFile(join(rpmsDir, builtRpms[0]), join(outputDir, rpmName));
      await chmod(join(outputDir, rpmName), 0o644);
      result.rpm = rpmName;
    } else {
      result.skipped.push("rpmbuild not installed");
    }
  } finally {
    await rm(workRoot, { recursive: true, force: true });
  }
  return result;
}
