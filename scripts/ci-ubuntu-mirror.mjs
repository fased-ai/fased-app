// CI runner configuration only; never used by the application or installer.
// Keep Ubuntu's signing key while tolerating an unavailable CI archive mirror.
import assert from "node:assert/strict";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { pathToFileURL } from "node:url";

const archives = [
  "https://archive.ubuntu.com/ubuntu/",
  "https://mirrors.edge.kernel.org/ubuntu/",
];

const portsArchives = ["https://ports.ubuntu.com/ubuntu-ports/"];

export function archivesForArch(arch = process.arch) {
  if (arch === "arm64" || arch === "aarch64") {
    return portsArchives;
  }
  return archives;
}

export function parseUbuntuRelease(osReleaseText) {
  const idMatch = /^ID=(?:"([^"]+)"|([^\s"]+))$/m.exec(osReleaseText);
  const id = idMatch?.[1] ?? idMatch?.[2] ?? "";
  assert.equal(
    id,
    "ubuntu",
    `Expected Ubuntu CI runner, got ID=${id || "unknown"}`,
  );

  const versionMatch = /^VERSION_ID=(?:"([^"]+)"|([^\s"]+))$/m.exec(
    osReleaseText,
  );
  const versionId = versionMatch?.[1] ?? versionMatch?.[2] ?? "";
  const major = Number.parseInt(versionId.split(".")[0], 10);
  assert.ok(
    Number.isFinite(major) && major >= 24,
    `Expected Ubuntu 24.04+ CI runner, got VERSION_ID=${versionId || "unknown"}`,
  );

  const codenameMatch = /^VERSION_CODENAME=(?:"([^"]+)"|([^\s"]+))$/m.exec(
    osReleaseText,
  );
  const codename = codenameMatch?.[1] ?? codenameMatch?.[2] ?? "";
  assert.match(
    codename,
    /^[a-z][a-z0-9-]+$/,
    `Expected valid Ubuntu VERSION_CODENAME, got ${codename || "missing"}`,
  );

  return { versionId, codename };
}

export async function selectArchiveMirror(probe, arch = process.arch) {
  const candidates = archivesForArch(arch);
  const reachable = await Promise.all(
    candidates.map(async (uri) => {
      try {
        return await probe(uri);
      } catch {
        return false;
      }
    }),
  );
  const selected = candidates.find((_, index) => reachable[index]);
  assert.ok(selected, "No reachable Ubuntu archive for CI");
  return selected;
}

export function mainArchiveSources(source, mirror, arch = process.arch) {
  const candidates = archivesForArch(arch);
  assert.ok(
    candidates.includes(mirror),
    "Expected a known HTTPS Ubuntu archive",
  );
  const ubuntuSource =
    arch === "arm64" || arch === "aarch64"
      ? /^URIs: (?:(?:http|https):\/\/(?:azure\.ports|ports|security)\.ubuntu\.com\/ubuntu-ports\/?|mirror\+file:\/etc\/apt\/apt-mirrors\.txt)[ \t]*$/m
      : /^URIs: (?:(?:http|https):\/\/(?:azure\.archive|archive|security)\.ubuntu\.com\/ubuntu\/?|mirror\+file:\/etc\/apt\/apt-mirrors\.txt)[ \t]*$/m;
  let replaced = 0;
  const result = source
    .split(/(\n\s*\n)/)
    .map((stanza) => {
      if (!ubuntuSource.test(stanza)) {
        assert.ok(
          !(
            /^URIs:/m.test(stanza) &&
            /^Signed-By: \/usr\/share\/keyrings\/ubuntu-archive-keyring\.gpg[ \t]*$/m.test(
              stanza,
            )
          ),
          "Expected a supported Ubuntu archive URI",
        );
        return stanza;
      }
      assert.match(
        stanza,
        /^Signed-By: \/usr\/share\/keyrings\/ubuntu-archive-keyring\.gpg\s*$/m,
        "Ubuntu mirror must retain the distribution signing key",
      );
      assert.doesNotMatch(
        stanza,
        /^(Trusted|Allow-Insecure|Allow-Weak|Allow-Downgrade-To-Insecure):/im,
      );
      replaced++;
      return stanza.replace(ubuntuSource, `URIs: ${mirror}`);
    })
    .join("");
  assert.ok(
    replaced > 0,
    "Expected GitHub Ubuntu archive or image mirror list; inspect runner sources before changing acquisition",
  );
  return result;
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  assert.equal(process.env.GITHUB_ACTIONS, "true");
  assert.equal(process.platform, "linux");
  assert.notEqual(process.getuid(), 0);
  const { codename } = parseUbuntuRelease(
    await readFile("/etc/os-release", "utf8"),
  );
  const source = await readFile(
    "/etc/apt/sources.list.d/ubuntu.sources",
    "utf8",
  );
  console.log(
    source
      .split("\n")
      .filter((line) => line.startsWith("URIs:"))
      .join("\n"),
  );
  // Probe once rather than making APT retry a dead mirror for every index.
  // APT still verifies the archive with the distribution signing key.
  const mirror = await selectArchiveMirror(async (uri) => {
    const response = await fetch(new URL(`dists/${codename}/InRelease`, uri), {
      method: "GET",
      redirect: "error",
      signal: AbortSignal.timeout(5000),
    });
    await response.body?.cancel();
    return response.ok;
  });
  const result = mainArchiveSources(source, mirror);
  await mkdir(".evidence", { recursive: true });
  await writeFile(".evidence/ubuntu.sources", result, { mode: 0o644 });
}
