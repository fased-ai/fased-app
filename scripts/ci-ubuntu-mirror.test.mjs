import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import {
  mainArchiveSources,
  parseUbuntuRelease,
  selectArchiveMirror,
} from "./ci-ubuntu-mirror.mjs";

const archive = "https://archive.ubuntu.com/ubuntu/";
const kernel = "https://mirrors.edge.kernel.org/ubuntu/";

const source = `Types: deb
URIs: http://azure.archive.ubuntu.com/ubuntu/
Suites: noble noble-updates noble-backports
Components: main restricted universe multiverse
Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg

Types: deb
URIs: http://security.ubuntu.com/ubuntu/
Suites: noble-security
Components: main restricted universe multiverse
Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg
`;

test("a reachable mirror preserves suites and distribution signing", () => {
  assert.equal(
    mainArchiveSources(source, archive),
    source
      .replace("http://azure.archive.ubuntu.com/ubuntu/", archive)
      .replace("http://security.ubuntu.com/ubuntu/", archive),
  );
  assert.throws(() => mainArchiveSources(source, "https://foreign.example/"));
});

test("CI probes mirrors once and refuses when none responds", async () => {
  const probes = [];
  const selected = await selectArchiveMirror(async (url) => {
    probes.push(url);
    return url.startsWith(kernel);
  });
  assert.equal(selected, kernel);
  assert.deepEqual(new Set(probes), new Set([archive, kernel]));
  assert.equal(await selectArchiveMirror(async () => true), archive);
  await assert.rejects(
    selectArchiveMirror(async () => false),
    /reachable/,
  );
});

test("the official runner mirror-list source bypasses Azure without changing trust", () => {
  const mirrorList = source.replace(
    "http://azure.archive.ubuntu.com/ubuntu/",
    "mirror+file:/etc/apt/apt-mirrors.txt",
  );
  assert.equal(
    mainArchiveSources(mirrorList, archive),
    mainArchiveSources(source, archive),
  );
  assert.throws(
    () =>
      mainArchiveSources(
        mirrorList.replace("apt-mirrors.txt", "unknown.txt"),
        archive,
      ),
    /Expected/,
  );
});

test("runner changes and unsigned or trust-bypassing sources fail closed", () => {
  assert.throws(
    () =>
      mainArchiveSources(
        source
          .replaceAll("azure.archive.ubuntu.com", "other.example")
          .replaceAll("security.ubuntu.com", "other.example"),
        archive,
      ),
    /Expected/,
  );
  assert.throws(
    () =>
      mainArchiveSources(source.replaceAll("Signed-By:", "Other:"), archive),
    /signing key/,
  );
  assert.throws(() =>
    mainArchiveSources(
      source.replace("Types: deb", "Types: deb\nTrusted: yes"),
      archive,
    ),
  );
});

test("optional native compatibility and dual-track packaging prepare sources without root project execution", () => {
  for (const rel of [
    "../.github/workflows/desktop-compatibility.yml",
    "../.github/workflows/dual-track-package.yml",
  ]) {
    const workflow = readFileSync(new URL(rel, import.meta.url), "utf8");
    assert.match(
      workflow,
      /node scripts\/ci-ubuntu-mirror.mjs\n\s+sudo install -m 0644 .evidence\/ubuntu.sources \/etc\/apt\/sources.list.d\/ubuntu.sources\n\s+sudo apt-get update/,
    );
    assert.doesNotMatch(
      workflow,
      /sudo (?:node|npm|bash)|allow-unauthenticated|trusted=yes/,
    );
  }
});

test("arm64 runners use official Ubuntu Ports archive while preserving signing trust", async () => {
  const ports = "https://ports.ubuntu.com/ubuntu-ports/";
  const armSource = source
    .replace(
      "http://azure.archive.ubuntu.com/ubuntu/",
      "http://azure.ports.ubuntu.com/ubuntu-ports/",
    )
    .replace("http://security.ubuntu.com/ubuntu/", ports);
  assert.throws(() => mainArchiveSources(armSource, archive, "amd64"));
  assert.throws(() => mainArchiveSources(source, ports, "amd64"));
  const selected = await selectArchiveMirror(
    async (url) => url === ports,
    "arm64",
  );
  assert.equal(selected, ports);
  assert.equal(
    mainArchiveSources(armSource, ports, "arm64"),
    armSource.replace("http://azure.ports.ubuntu.com/ubuntu-ports/", ports),
  );
});

test("parseUbuntuRelease accepts Ubuntu 24.04, 26.04, and 26.10 and rejects older or invalid metadata", () => {
  assert.deepEqual(
    parseUbuntuRelease(
      'ID=ubuntu\nVERSION_ID="24.04"\nVERSION_CODENAME=noble\n',
    ),
    { versionId: "24.04", codename: "noble" },
  );
  assert.deepEqual(
    parseUbuntuRelease(
      'ID=ubuntu\nVERSION_ID="26.04"\nVERSION_CODENAME="resolute"\n',
    ),
    { versionId: "26.04", codename: "resolute" },
  );
  assert.deepEqual(
    parseUbuntuRelease(
      'ID=ubuntu\nVERSION_ID="26.10"\nVERSION_CODENAME=stonking\n',
    ),
    { versionId: "26.10", codename: "stonking" },
  );
  assert.throws(() =>
    parseUbuntuRelease(
      'ID=ubuntu\nVERSION_ID="22.04"\nVERSION_CODENAME=jammy\n',
    ),
  );
  assert.throws(() =>
    parseUbuntuRelease('ID=fedora\nVERSION_ID="45"\nVERSION_CODENAME=raw\n'),
  );
  assert.throws(() => parseUbuntuRelease('ID=ubuntu\nVERSION_ID="26.04"\n'));
});
