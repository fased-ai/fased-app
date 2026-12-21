import { execFileSync } from "node:child_process";
import { mkdir, readFile, writeFile } from "node:fs/promises";
import { createHash } from "node:crypto";
import { resolve } from "node:path";

await mkdir(".evidence/bin", { recursive: true });
const windows = process.platform === "win32";
const output = resolve(`.evidence/bin/fased-desktop${windows ? ".exe" : ""}`);
const tags =
  process.platform === "linux"
    ? "production,webkit2_41"
    : windows
      ? "production,wv2runtime.embed"
      : "production";
const environment = { ...process.env, CGO_ENABLED: windows ? "0" : "1" };
const version = process.env.FASED_RELEASE_VERSION;
if (version && !/^[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$/.test(version))
  throw Error("Invalid native release version");
// A direct Go build must declare the framework normally supplied by native
// packaging. Wails' macOS frontend references UTType on current Apple SDKs.
if (process.platform === "darwin")
  environment.CGO_LDFLAGS = [
    process.env.CGO_LDFLAGS,
    "-framework UniformTypeIdentifiers",
  ]
    .filter(Boolean)
    .join(" ");
if (process.platform === "linux")
  environment.CGO_LDFLAGS = [process.env.CGO_LDFLAGS, "-Wl,-z,relro,-z,now"]
    .filter(Boolean)
    .join(" ");
await writeFile(
  ".evidence/desktop-build.json",
  JSON.stringify(
    {
      platform: process.platform,
      arch: process.arch,
      status: "building",
      unsignedEngineeringBuild: true,
    },
    null,
    2,
  ) + "\n",
);
execFileSync(
  "go",
  [
    "-C",
    "desktop",
    "build",
    "-buildvcs=false",
    "-trimpath",
    "-tags",
    version ? `${tags},fased_release` : tags,
    "-ldflags",
    version
      ? `-s -w -X github.com/fased-ai/fased-app/internal/core.Version=${version} -X github.com/fased-ai/fased-app/internal/onchain.FasedReleaseBuild=true`
      : "-s -w",
    "-o",
    output,
    ".",
  ],
  {
    stdio: "inherit",
    env: environment,
  },
);
const data = await readFile(output);
await writeFile(
  ".evidence/desktop-build.json",
  JSON.stringify(
    {
      platform: process.platform,
      arch: process.arch,
      bytes: data.length,
      sha256: createHash("sha256").update(data).digest("hex"),
      unsignedEngineeringBuild: true,
    },
    null,
    2,
  ) + "\n",
);
