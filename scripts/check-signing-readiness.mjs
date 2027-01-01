import { execFileSync } from "node:child_process";
import { pathToFileURL } from "node:url";

const MANIFEST_SECRETS = [
  "FASED_MANIFEST_PUBKEY_HEX",
  "FASED_MANIFEST_ED25519_PRIVATE_KEY",
];
const MACOS_CERT_SECRETS = [
  "APPLE_CERT_P12_BASE64",
  "APPLE_CERT_PASSWORD",
  "APPLE_SIGNING_IDENTITY",
];
const MACOS_NOTARY_APPLE_ID = [
  "APPLE_ID",
  "APPLE_TEAM_ID",
  "APPLE_APP_PASSWORD",
];
const WINDOWS_CERT_SECRETS = [
  "WINDOWS_SIGN_CERT_PFX_BASE64",
  "WINDOWS_SIGN_CERT_PASSWORD",
];

/**
 * Evaluate whether GitHub Actions secrets satisfy dual-track-package.yml signed release gates.
 */
export function evaluateSigningSecrets(secretNames, releaseNames = []) {
  const names = (items) =>
    items.map((s) => (typeof s === "string" ? s : s?.name));
  const present = new Set(names(secretNames));
  const assembly = new Set([...present, ...names(releaseNames)]);
  // The hosted runner creates a new keychain. A profile name alone is insufficient.
  const missingMacos = [...MACOS_CERT_SECRETS, ...MACOS_NOTARY_APPLE_ID].filter(
    (name) => !present.has(name),
  );
  const missingWindows = WINDOWS_CERT_SECRETS.filter(
    (name) => !present.has(name),
  );
  // Only assembly sees the release environment. Earlier builds embed the public key.
  const missingManifest = MANIFEST_SECRETS.filter(
    (name) =>
      !(name === "FASED_MANIFEST_PUBKEY_HEX" ? present : assembly).has(name),
  );
  const missingRpm = ["FASED_RPM_PRIVATE_KEY", "FASED_RPM_FINGERPRINT"].filter(
    (name) => !assembly.has(name),
  );
  const rpmReady = missingRpm.length === 0;
  const manifestReady = missingManifest.length === 0;
  const macosReady = missingMacos.length === 0;
  const windowsReady = missingWindows.length === 0;

  return {
    macosReady,
    windowsReady,
    manifestReady,
    missingManifest,
    rpmReady,
    missingRpm,
    linuxCredentialsPresent: manifestReady && rpmReady,
    allSignedReady: macosReady && windowsReady && manifestReady && rpmReady,
    linuxDesktopSigned: false,
    linuxSigningNote:
      "RPM signing is separate from Linux artifact provenance. DEB and AppImage use attestations.",
    missingMacos,
    missingWindows,
  };
}

function repositoryReadiness(repo) {
  const gh = (...args) =>
    execFileSync("gh", args, {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    }).trim();
  const target =
    repo ||
    gh("repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner");
  if (!/^[\w.-]+\/[\w.-]+$/.test(target))
    throw new Error("Expected owner/repository");
  const list = (path) =>
    gh(
      "api",
      "repos/" + target + "/" + path,
      "--paginate",
      "--jq",
      ".secrets[].name",
    )
      .split("\n")
      .filter(Boolean);
  const build = list("actions/secrets");
  if (gh("api", "repos/" + target, "--jq", ".owner.type") === "Organization") {
    build.push(...list("actions/organization-secrets"));
  }
  return evaluateSigningSecrets(build, list("environments/release/secrets"));
}

function parseArgs(argv) {
  const opts = {
    repo: "",
    secretsJson: "",
    json: false,
    requireSigned: false,
    requireLinuxCredentials: false,
  };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === "--repo" && argv[i + 1]) {
      opts.repo = argv[++i];
    } else if (arg === "--secrets-json" && argv[i + 1]) {
      opts.secretsJson = argv[++i];
    } else if (arg === "--json") {
      opts.json = true;
    } else if (arg === "--require-linux-credentials") {
      opts.requireLinuxCredentials = true;
    } else if (arg === "--require-signed") {
      opts.requireSigned = true;
    } else if (arg === "--help" || arg === "-h") {
      console.log(
        "Usage: node scripts/check-signing-readiness.mjs [--repo owner/name] [--secrets-json JSON] [--json] [--require-linux-credentials] [--require-signed]",
      );
      process.exit(0);
    } else {
      throw new Error(`Unknown argument: ${arg}`);
    }
  }
  return opts;
}

if (
  process.argv[1] &&
  pathToFileURL(process.argv[1]).href === import.meta.url
) {
  try {
    const opts = parseArgs(process.argv.slice(2));
    const status = opts.secretsJson
      ? evaluateSigningSecrets(JSON.parse(opts.secretsJson))
      : repositoryReadiness(opts.repo);
    if (opts.json) {
      console.log(JSON.stringify(status, null, 2));
    } else {
      console.log(
        `Signing secret names present for Linux ${status.linuxCredentialsPresent}, macOS ${status.macosReady}, Windows ${status.windowsReady}, RPM ${status.rpmReady}, manifest ${status.manifestReady}, allSignedReady ${status.allSignedReady}`,
      );
      if (status.missingRpm.length)
        console.log("Missing RPM secrets: " + status.missingRpm.join(", "));
      if (status.missingManifest.length) {
        console.log(
          `Missing manifest secrets: ${status.missingManifest.join(", ")}`,
        );
      }
      if (status.missingMacos.length) {
        console.log(`Missing macOS secrets: ${status.missingMacos.join(", ")}`);
      }
      if (status.missingWindows.length) {
        console.log(
          `Missing Windows secrets: ${status.missingWindows.join(", ")}`,
        );
      }
    }
    if (
      (opts.requireSigned && !status.allSignedReady) ||
      (opts.requireLinuxCredentials && !status.linuxCredentialsPresent)
    ) {
      process.exit(1);
    }
  } catch (err) {
    console.error(`ERROR: ${err.message}`);
    process.exit(1);
  }
}
