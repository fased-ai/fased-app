import test from "node:test";
import assert from "node:assert/strict";
import {
  renderDualTrackCliEntry,
  renderWindowsEntry,
} from "./render-install-entry.mjs";
import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const unixTemplate = readFileSync(
  new URL("../install.sh", import.meta.url),
  "utf8",
);
const windowsTemplate = readFileSync(
  new URL("../install.ps1", import.meta.url),
  "utf8",
);

function assertShellSyntax(script) {
  const dir = mkdtempSync(join(tmpdir(), "fased-entry-syntax-"));
  try {
    const entry = join(dir, "install.sh");
    writeFileSync(entry, script);
    const parsed = spawnSync("bash", ["-n", entry]);
    assert.equal(parsed.status, 0, parsed.stderr.toString());
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

const unixTargets = [
  { os: "linux", arch: "amd64", archive: Buffer.from("linux-amd64-archive") },
  { os: "linux", arch: "arm64", archive: Buffer.from("linux-arm64-archive") },
  { os: "darwin", arch: "arm64", archive: Buffer.from("darwin-arm64-archive") },
  { os: "darwin", arch: "amd64", archive: Buffer.from("darwin-amd64-archive") },
];

test("renderDualTrackCliEntry refuses missing or uncontrolled targets", () => {
  assert.throws(() => renderDualTrackCliEntry(unixTemplate, {}));
  assert.throws(() =>
    renderDualTrackCliEntry(unixTemplate, {
      version: "1.0.0",
      targets: [
        {
          os: "linux",
          arch: "amd64",
          archive: Buffer.from("x"),
          url: "http://attacker.invalid/fased.tar.gz",
        },
      ],
    }),
  );
  assert.throws(() =>
    renderDualTrackCliEntry(unixTemplate, {
      version: "1.0.0",
      ca: Buffer.from("untrusted CA"),
      targets: unixTargets,
    }),
  );
  assert.throws(() =>
    renderDualTrackCliEntry(unixTemplate, {
      version: "1.0.0",
      targets: [unixTargets[0], unixTargets[0]],
    }),
  );
});

test("signed installer rejects stale and future offers before download", () => {
  const now = Math.floor(Date.now() / 1000);
  for (const issuedAt of [now - 3600, now + 3600]) {
    const config = {
      version: "1.0.0",
      targets: unixTargets,
      issuedAt,
      expiresAt: issuedAt + 600,
    };
    const script = renderDualTrackCliEntry(unixTemplate, config);
    // A missing or late check must never trigger a real installation.
    const result = spawnSync(
      "bash",
      ["-c", "curl() { exit 99; }\n" + script, "install.sh", "--local"],
      {
        env: { PATH: "/usr/bin:/bin", HOME: "/dev/null" },
        encoding: "utf8",
      },
    );
    assert.equal(result.status, 1);
    assert.match(result.stderr, /outside its signed validity interval/);
  }
  assert.throws(
    () =>
      renderDualTrackCliEntry(unixTemplate, {
        version: "1.0.0",
        targets: unixTargets,
        issuedAt: now,
      }),
    /validity interval/,
  );
});

test("unified install.sh pins GitHub release archives, passes bash -n, and rejects bypass flags", () => {
  for (const [name, template] of [["install.sh", unixTemplate]]) {
    const unstamped = spawnSync("bash", ["-c", template, name, "--remote"]);
    assert.equal(unstamped.status, 1);
    assert.match(unstamped.stderr.toString(), /No trusted installer release/);

    const script = renderDualTrackCliEntry(template, {
      version: "1.0.0",
      targets: unixTargets,
    });
    assert.doesNotMatch(script, /@[A-Z0-9_]+@/);
    assert.doesNotMatch(
      script,
      /fased-install-linux|fased-signer|darwin_entry/,
    );
    assert.match(
      script,
      /https:\/\/github\.com\/fased-ai\/fased-app\/releases\/download\/v1\.0\.0\/fased-app-linux-amd64\.tar\.gz/,
    );
    assert.match(
      script,
      /https:\/\/github\.com\/fased-ai\/fased-app\/releases\/download\/v1\.0\.0\/fased-app-darwin-arm64\.zip/,
    );
    assertShellSyntax(script);

    for (const flag of ["--insecure", "--skip-verify", "--development"]) {
      const r = spawnSync("bash", ["-c", script, name, flag]);
      assert.equal(r.status, 1);
      assert.match(r.stderr.toString(), /Unknown option/);
    }

    // --url requires --connect and validates https:// / loopback URL format.
    const urlWithoutConnect = spawnSync("bash", [
      "-c",
      script,
      name,
      "--local",
      "--url",
      "https://box.tailnet.ts.net",
    ]);
    assert.equal(urlWithoutConnect.status, 1);
    assert.match(
      urlWithoutConnect.stderr.toString(),
      /--url requires --connect/,
    );

    const badConnectUrl = spawnSync("bash", [
      "-c",
      script,
      name,
      "--connect",
      "--url",
      "http://evil.example/connect",
    ]);
    assert.equal(badConnectUrl.status, 1);
    assert.match(badConnectUrl.stderr.toString(), /https:\/\//);
    assert.match(script, /connect --url "\$connect_url"/);

    // --remote aliases to --server cleanly and rejects incompatible local-only flags.
    const remoteNoAuto = spawnSync("bash", [
      "-c",
      script,
      name,
      "--remote",
      "--no-autostart",
    ]);
    assert.equal(remoteNoAuto.status, 1);
    assert.match(remoteNoAuto.stderr.toString(), /--no-autostart/);

    // --hardened is strictly --server-only.
    const localHardened = spawnSync("bash", [
      "-c",
      script,
      name,
      "--local",
      "--hardened",
    ]);
    assert.equal(localHardened.status, 1);
    assert.match(
      localHardened.stderr.toString(),
      /--hardened requires --server/,
    );

    assert.match(script, /--hardened/);
    assert.match(script, /--keep-public-ssh/);
    assert.match(script, /--no-open/);
    assert.match(script, /server tailscale/);
    assert.match(script, /development_only == 0 && -z \$\{CI:-\}/);
    assert.match(
      script,
      /if \[\[ \$hardened == 1 && \$explicit_transport == 0/,
    );
    assert.doesNotMatch(script, /Choose \[local\/server/);
    assert.doesNotMatch(script, /Enable private HTTPS with Tailscale now/);

    // --keep-public-ssh requires --server and --no-open rejects --server.
    const badKeepSSH = spawnSync("bash", [
      "-c",
      script,
      name,
      "--local",
      "--keep-public-ssh",
    ]);
    assert.equal(badKeepSSH.status, 1);
    assert.match(badKeepSSH.stderr.toString(), /--keep-public-ssh requires/);

    const badNoOpen = spawnSync("bash", [
      "-c",
      script,
      name,
      "--server",
      "--no-open",
    ]);
    assert.equal(badNoOpen.status, 1);
    assert.match(badNoOpen.stderr.toString(), /--no-open is only supported/);

    // --local --uninstall --purge is allowed (fails only because no binary is installed in test HOME).
    const localPurge = spawnSync(
      "bash",
      ["-c", script, name, "--local", "--uninstall", "--purge"],
      {
        env: {
          ...process.env,
          HOME: mkdtempSync(join(tmpdir(), "fased-home-")),
        },
      },
    );
    assert.equal(localPurge.status, 1);
    assert.match(
      localPurge.stderr.toString(),
      /No installed Fased Local binary/,
    );
  }

  const vpsHardened = readFileSync(
    new URL("../deploy/vps-install-hardened.sh", import.meta.url),
    "utf8",
  );
  assert.match(vpsHardened, /server install/);
  assert.match(vpsHardened, /--hardened/);
});

test("renderDualTrackCliEntry supports loopback HTTPS fixture profile only when fixture=true", () => {
  const fixtureScript = renderDualTrackCliEntry(unixTemplate, {
    version: "1.0.0",
    fixture: true,
    ca: Buffer.from("fixture-ca-pem"),
    targets: [
      {
        os: "linux",
        arch: "amd64",
        archive: Buffer.from("fixture-tgz"),
        url: "https://127.0.0.1:24443/fased-app-linux-amd64.tar.gz",
      },
    ],
  });
  assert.match(fixtureScript, /development_only='1'/);
  assertShellSyntax(fixtureScript);

  assert.throws(() =>
    renderDualTrackCliEntry(unixTemplate, {
      version: "1.0.0",
      fixture: true,
      ca: Buffer.from("fixture-ca-pem"),
      targets: [
        {
          os: "linux",
          arch: "amd64",
          archive: Buffer.from("fixture-tgz"),
          url: "https://outside.example/fased.tar.gz",
        },
      ],
    }),
  );
});

test("renderWindowsEntry pins release URLs, digests, and validates targets", () => {
  const winAmdBytes = Buffer.from("fake windows amd64 zip archive");
  const winArmBytes = Buffer.from("fake windows arm64 zip archive");
  const winAmdSha = createHash("sha256").update(winAmdBytes).digest("hex");
  const winArmSha = createHash("sha256").update(winArmBytes).digest("hex");

  const psScript = renderWindowsEntry(windowsTemplate, {
    version: "1.0.0",
    targets: [
      { arch: "amd64", archive: winAmdBytes },
      { arch: "arm64", archive: winArmBytes },
    ],
  });
  assert.doesNotMatch(psScript, /@[A-Z0-9_]+@/);
  assert.match(
    psScript,
    /https:\/\/github\.com\/fased-ai\/fased-app\/releases\/download\/v1\.0\.0\/fased-app-windows-amd64\.zip/,
  );
  assert.match(
    psScript,
    /https:\/\/github\.com\/fased-ai\/fased-app\/releases\/download\/v1\.0\.0\/fased-app-windows-arm64\.zip/,
  );
  assert.ok(psScript.includes(winAmdSha));
  assert.ok(psScript.includes(winArmSha));
  assert.match(psScript, /\$EntryVersion = '1\.0\.0'/);
  assert.match(psScript, /\$DevelopmentOnly = '0'/);

  const psFixture = renderWindowsEntry(windowsTemplate, {
    version: "1.0.0",
    fixture: true,
    targets: [
      {
        arch: "amd64",
        archive: winAmdBytes,
        url: "https://127.0.0.1:24443/fased-win.zip",
      },
    ],
  });
  assert.match(psFixture, /\$DevelopmentOnly = '1'/);

  assert.throws(() =>
    renderWindowsEntry(windowsTemplate, {
      version: "1.0.0",
      targets: [
        {
          arch: "amd64",
          archive: winAmdBytes,
          url: "http://evil.invalid/w.zip",
        },
      ],
    }),
  );
  assert.throws(() =>
    renderWindowsEntry(windowsTemplate, {
      version: "1.0.0",
      targets: [
        { arch: "amd64", archive: winAmdBytes },
        { arch: "amd64", archive: winAmdBytes },
      ],
    }),
  );
  assert.throws(() =>
    renderWindowsEntry(windowsTemplate, {
      version: "bad",
      targets: [{ arch: "amd64", archive: winAmdBytes }],
    }),
  );
});

test("install.ps1 enforces fail-closed TLS, SHA-256 pre-extraction verification, and balanced syntax", () => {
  const hashIdx = windowsTemplate.indexOf(
    "Get-FileHash -LiteralPath $ZipPath -Algorithm SHA256",
  );
  const expandIdx = windowsTemplate.indexOf(
    "[System.IO.Compression.ZipFile]::OpenRead($ZipPath)",
  );
  assert.ok(
    hashIdx > 0 && expandIdx > hashIdx,
    "SHA-256 verification must precede entry-validated ZipFile extraction",
  );
  assert.ok(
    !windowsTemplate.includes("Expand-Archive"),
    "install.ps1 must not use unsafe Expand-Archive",
  );
  assert.ok(
    windowsTemplate.includes("Archive entry escapes destination directory"),
    "install.ps1 must validate ZipFile entry paths against traversal",
  );

  for (const required of [
    "Set-StrictMode -Version Latest",
    "SecurityProtocolType]::Tls12",
    "AllowAutoRedirect = $false",
    "objects.githubusercontent.com",
    "release-assets.githubusercontent.com",
    "Refusing non-HTTPS download URL",
    "[string]$Url = ''",
    "'--url' $Url",
    "^127\\.0\\.0\\.1:([0-9]{4,5})$",
    "$ListenPort -lt 1024 -or $ListenPort -gt 65535",
    "[switch]$Local",
    "[switch]$Server",
    "[switch]$Connect",
    "[switch]$Uninstall",
    "[switch]$Purge",
    "[switch]$NoOpen",
    "$env:LOCALAPPDATA",
    "fased.cmd",
    "& $AppBin 'open'",
    "Remove-UserPath",
    "Cleanup-WindowsUninstallArtifacts",
  ]) {
    assert.ok(
      windowsTemplate.includes(required),
      `Missing required contract: ${required}`,
    );
  }
  assert.doesNotMatch(
    windowsTemplate,
    /Choose \[local\/server|SkipCertificateCheck|ServerCertificateValidationCallback/,
  );

  let mode = "code";
  const stack = [];
  for (let i = 0; i < windowsTemplate.length; i++) {
    const ch = windowsTemplate[i];
    const next = windowsTemplate[i + 1];
    if (mode === "comment") {
      if (ch === "\n") mode = "code";
      continue;
    }
    if (mode === "single") {
      if (ch === "'") {
        if (next === "'") i++;
        else mode = "code";
      }
      continue;
    }
    if (mode === "double") {
      if (ch === "`" && next !== undefined) {
        i++;
      } else if (ch === '"') {
        if (next === '"') i++;
        else mode = "code";
      }
      continue;
    }
    if (ch === "#") {
      mode = "comment";
    } else if (ch === "'") {
      mode = "single";
    } else if (ch === '"') {
      mode = "double";
    } else if (ch === "{" || ch === "(") {
      stack.push(ch);
    } else if (ch === "}") {
      assert.equal(stack.pop(), "{", `Unmatched } near index ${i}`);
    } else if (ch === ")") {
      assert.equal(stack.pop(), "(", `Unmatched ) near index ${i}`);
    }
  }
  assert.equal(
    mode,
    "code",
    `Unterminated string literal (${mode}) in install.ps1`,
  );
  assert.deepEqual(stack, [], "Unclosed delimiters in install.ps1");
});

test("Local setup distinguishes this computer, owner password and reopening", () => {
  for (const entry of [unixTemplate, windowsTemplate]) {
    assert.match(entry, /this computer only/i);
    assert.match(entry, /confirm your Owner Password/i);
    if (entry === unixTemplate) {
      assert.match(entry, /%q open.*"\$app_root\/fased-app"/);
      assert.match(entry, /%q service restart.*"\$app_root\/fased-app"/);
    } else {
      assert.match(entry, /fased open/);
      assert.match(entry, /fased service restart/);
    }
    assert.doesNotMatch(entry, /signed auto-updates/);
    assert.match(entry, /at least 6 characters/i);
  }
});

test("verification precedes setup and launchers are never trusted by name", () => {
  const guide = readFileSync(
    new URL("../docs/install.md", import.meta.url),
    "utf8",
  );
  assert.doesNotMatch(
    guide + unixTemplate,
    /install\.sh\s*\|\s*(sudo )?bash|install\.ps1.*\|\s*iex/,
  );
  assert.match(guide, /linux-trust\.mjs bootstrap .* cli/);
  assert.match(unixTemplate, /command -v fased[^-]/);
});
