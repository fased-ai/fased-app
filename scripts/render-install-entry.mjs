// Offline publisher/test tooling. It publishes nothing and creates no credentials.
import { createHash } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { pathToFileURL } from "node:url";

const sha = (value) => createHash("sha256").update(value).digest("hex");
const shell = (value) => "'" + String(value).replaceAll("'", "'\\''") + "'";
const psString = (value) => "'" + String(value).replaceAll("'", "''") + "'";
const validVersion = (version) =>
  /^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.-]+)?$/.test(version ?? "");

function releaseWindow({ issuedAt, expiresAt }) {
  if (issuedAt === undefined && expiresAt === undefined)
    return { ISSUED_AT: "0", EXPIRES_AT: "0" };
  if (
    !Number.isSafeInteger(issuedAt) ||
    issuedAt <= 0 ||
    !Number.isSafeInteger(expiresAt) ||
    expiresAt <= issuedAt
  )
    throw Error("Invalid installer validity interval");
  return { ISSUED_AT: String(issuedAt), EXPIRES_AT: String(expiresAt) };
}

function windowsTargetValues(config) {
  const { version, fixture = false } = config;
  if (!validVersion(version)) {
    throw Error("Valid release version required");
  }
  const rawTargets = config.targets ?? (config.archive ? [config] : []);
  if (!Array.isArray(rawTargets) || rawTargets.length === 0) {
    throw Error("Unique supported Windows targets (amd64/arm64) required");
  }
  const seen = new Set();
  return rawTargets.map((t) => {
    const arch = t?.arch;
    if (!["amd64", "arm64"].includes(arch) || seen.has(arch)) {
      throw Error("Unique supported Windows targets (amd64/arm64) required");
    }
    seen.add(arch);
    if (!t.archive?.length) {
      throw Error("Exact Windows archive bytes required");
    }
    const expectedUrl = `https://github.com/fased-ai/fased-app/releases/download/v${version}/fased-app-windows-${arch}.zip`;
    if (fixture) {
      if (!/^https:\/\/127\.0\.0\.1:[0-9]+\//.test(t.url ?? "")) {
        throw Error("Wrong controlled Windows fixture URL");
      }
    } else if (
      t.url !== undefined ||
      config.url !== undefined ||
      config.ca !== undefined ||
      t.ca !== undefined
    ) {
      throw Error("Public Windows entry cannot override URL or CA");
    }
    return {
      arch,
      url: fixture ? t.url : expectedUrl,
      sha256: sha(t.archive),
    };
  });
}

export function renderWindowsEntry(template, config) {
  const targets = windowsTargetValues(config);
  const values = {
    ...releaseWindow(config),
    ENTRY_VERSION: config.version,
    DEVELOPMENT_ONLY: config.fixture ? "1" : "0",
    WINDOWS_TARGET_BINDINGS:
      "switch ($TargetArch) {\n" +
      targets
        .map(
          (t) =>
            `${psString(t.arch)} {\n` +
            `  $ArchiveUrl = ${psString(t.url)}\n` +
            `  $ArchiveSha256 = ${psString(t.sha256)}\n` +
            "}",
        )
        .join("\n") +
      '\ndefault { Fail "No authenticated Windows package for windows-$TargetArch." }\n}',
  };
  const result = template.replace(/@([A-Z0-9_]+)@/g, (_, key) => {
    if (!(key in values)) throw Error("Unknown Windows installer stamp");
    return values[key];
  });
  if (/@[A-Z0-9_]+@/.test(result)) throw Error("Unstamped Windows installer");
  return result;
}

function dualTrackCliTargetValues(config) {
  const { version, fixture = false, ca } = config;
  if (!validVersion(version)) {
    throw Error("Valid release version required");
  }
  const rawTargets = config.targets ?? [];
  if (!Array.isArray(rawTargets) || rawTargets.length === 0) {
    throw Error("Non-empty CLI targets array required");
  }
  const seen = new Set();
  return rawTargets.map((t) => {
    const os = t?.os;
    const arch = t?.arch;
    if (
      !["darwin", "linux"].includes(os) ||
      !["amd64", "arm64"].includes(arch)
    ) {
      throw Error("Supported CLI targets are darwin/linux amd64/arm64");
    }
    const key = `${os}-${arch}`;
    if (seen.has(key)) {
      throw Error("Duplicate CLI target: " + key);
    }
    seen.add(key);
    if (!t.archive?.length) {
      throw Error("Exact CLI archive bytes required");
    }
    const ext = os === "darwin" ? "zip" : "tar.gz";
    const expectedUrl = `https://github.com/fased-ai/fased-app/releases/download/v${version}/fased-app-${key}.${ext}`;
    if (fixture) {
      if (
        !/^https:\/\/127\.0\.0\.1:[0-9]+\//.test(t.url ?? "") ||
        !(t.ca?.length || ca?.length)
      ) {
        throw Error("Wrong controlled CLI fixture profile");
      }
    } else if (t.url !== undefined || t.ca !== undefined || ca !== undefined) {
      throw Error("Public CLI entry cannot override URL or CA");
    }
    return {
      key,
      ext,
      url: fixture ? t.url : expectedUrl,
      sha256: sha(t.archive),
    };
  });
}

export function renderDualTrackCliEntry(template, config) {
  const targets = dualTrackCliTargetValues(config);
  const caBytes = config.fixture
    ? (config.ca ??
      config.targets?.find((t) => t.ca?.length)?.ca ??
      Buffer.alloc(0))
    : Buffer.alloc(0);
  const values = {
    ...releaseWindow(config),
    ENTRY_VERSION: config.version,
    DEVELOPMENT_ONLY: config.fixture ? "1" : "0",
    FIXTURE_CA_BASE64: config.fixture
      ? Buffer.from(caBytes).toString("base64")
      : "",
    CLI_TARGET_BINDINGS:
      'case "$target" in\n' +
      targets
        .map(
          (t) =>
            `${t.key})\n` +
            `  archive_url=${shell(t.url)}\n` +
            `  archive_sha256=${shell(t.sha256)}\n` +
            `  archive_ext=${shell(t.ext)}\n` +
            ";;",
        )
        .join("\n") +
      '\n*) die "No authenticated CLI package for $target." ;;\nesac',
  };
  const result = template.replace(/@([A-Z0-9_]+)@/g, (_, key) => {
    if (!(key in values)) throw Error("Unknown CLI installer stamp");
    return values[key];
  });
  if (/@[A-Z0-9_]+@/.test(result)) throw Error("Unstamped CLI installer");
  return result;
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  if (process.argv.length !== 4)
    throw Error(
      "Usage: node scripts/render-install-entry.mjs CONFIG_JSON OUTPUT",
    );
  const config = JSON.parse(await readFile(process.argv[2], "utf8"));
  if (process.argv[3].endsWith(".ps1")) {
    const loadWinTarget = async (target) => ({
      ...target,
      archive: await readFile(target.archive),
    });
    const loaded = config.targets
      ? {
          ...config,
          targets: await Promise.all(
            config.targets.map((target) =>
              loadWinTarget({ ...config, ...target, targets: undefined }),
            ),
          ),
        }
      : await loadWinTarget(config);
    const result = renderWindowsEntry(
      await readFile(new URL("../install.ps1", import.meta.url), "utf8"),
      loaded,
    );
    await writeFile(process.argv[3], result, { mode: 0o600, flag: "wx" });
  } else {
    const templateUrl = new URL("../install.sh", import.meta.url);
    const loadCliTarget = async (target) => ({
      ...target,
      archive: await readFile(target.archive),
      ...(target.ca ? { ca: await readFile(target.ca) } : {}),
    });
    const loaded = {
      ...config,
      ...(config.ca ? { ca: await readFile(config.ca) } : {}),
      targets: await Promise.all((config.targets ?? []).map(loadCliTarget)),
    };
    const result = renderDualTrackCliEntry(
      await readFile(templateUrl, "utf8"),
      loaded,
    );
    await writeFile(process.argv[3], result, { mode: 0o500, flag: "wx" });
  }
}
