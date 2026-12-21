import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile, writeFile, mkdir } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const compatible = [
  "moonshot",
  "moonshot-intl",
  "kimi-code",
  "ollama-cloud",
  "google",
  "openrouter",
  "qwen",
  "opencode",
];
export const digest = (value) =>
  createHash("sha256").update(value).digest("hex");
export function validateRegistry(r) {
  assert.equal(r.version, 1);
  assert.equal(r.policy, "latest-only");
  assert.ok(
    ["openai", "anthropic", "xai", "local", ...compatible].includes(r.provider),
  );
  assert.ok(
    r.expiresAt > r.reviewedAt && r.expiresAt - r.reviewedAt <= 31 * 86400,
  );
  assert.ok(r.models.length > 0 && r.models.length <= 16);
  const ids = new Set();
  for (const m of r.models) {
    const patterns = {
      local:
        /^(?:gemma\d+:(?:e[24]b|cloud)|google\/gemma-\d+-(?:e[24]b|E[24]B-it))$/,
      openai: /^gpt-\d+(?:\.\d+)?-(?:sol|terra|astra)$/,
      anthropic: /^claude-(?:haiku|sonnet|opus|fable)-\d+-\d+$/,
      xai: /^grok-\d+(?:\.\d+)?$/,
      moonshot: /^kimi-k\d+(?:\.\d+)?-pro$/,
      "ollama-cloud": /^ollama-cloud\/gemma\d+(?:\.\d+)?:31b$/,
      "kimi-code": /^kimi-code\/k\d+(?:\.\d+)?-pro(?:-highspeed)?$/,
      "moonshot-intl": /^moonshot-intl\/kimi-k\d+(?:\.\d+)?-pro$/,
      google: /^gemini-\d+(?:\.\d+)?-flash$/,
      openrouter: /^google\/gemini-\d+(?:\.\d+)?-flash$/,
      qwen: /^qwen\d+(?:\.\d+)?-flash$/,
      opencode: /^opencode\/deepseek-v\d+(?:\.\d+)?-flash$/,
    };
    assert.match(m.id, patterns[r.provider]);
    if (
      compatible.includes(r.provider) &&
      !["kimi-code", "ollama-cloud"].includes(r.provider)
    )
      assert.equal(m.currency, r.provider === "moonshot" ? "CNY" : "USD");
    if (r.provider === "moonshot-intl") assert.equal(m.cacheWrite, m.input);
    if (r.provider !== "openai") assert.equal(m.provider, r.provider);
    if (r.provider === "xai")
      assert.equal(m.billableOutputTokens, m.contextTokens);
    assert.ok(!ids.has(m.id));
    ids.add(m.id);
    assert.ok(
      m.contextTokens >= 32000 &&
        m.outputTokens >= 1024 &&
        (["local", "kimi-code", "ollama-cloud"].includes(r.provider)
          ? m.input === 0 && m.output === 0 && m.cached === 0
          : m.input > 0 && m.output > 0) &&
        m.cached >= 0 &&
        m.cached <= m.input,
    );
    assert.ok(["none", "low"].includes(m.reasoning));
    if (r.provider === "openai")
      assert.equal(
        m.source,
        "https://developers.openai.com/api/docs/models/" + m.id + ".md",
      );
    sourceAllowed(r.provider, m.source);
    if (m.contract) sourceAllowed(r.provider, m.contract);
  }
  for (const source of Object.values(r.sources))
    sourceAllowed(r.provider, source);
}
function sourceAllowed(provider, source) {
  const u = new URL(source);
  assert.ok(!u.username && !u.password && !u.search && !u.hash);
  if (provider === "local") {
    assert.ok(
      (u.origin === "https://lmstudio.ai" &&
        (u.pathname.startsWith("/models/google/gemma-") ||
          u.pathname.startsWith("/docs/developer/openai-compat/"))) ||
        (u.origin === "https://huggingface.co" &&
          /^\/google\/gemma-\d+-E[24]B-it$/.test(u.pathname)) ||
        (u.origin === "https://docs.vllm.ai" &&
          u.pathname === "/en/latest/serving/online_serving/") ||
        (u.origin === "https://ollama.com" &&
          (u.pathname.startsWith("/library/") || u.pathname === "/search")) ||
        (u.origin === "https://docs.ollama.com" &&
          [
            "/api/openai-compatibility",
            "/api/authentication",
            "/cloud",
          ].includes(u.pathname)),
    );
    return;
  }
  if (
    provider === "qwen" &&
    u.origin === "https://raw.githubusercontent.com" &&
    u.pathname === "/QwenLM/qwen-code/main/docs/users/configuration/auth.md"
  )
    return;
  if (
    provider === "xai" &&
    ((u.origin === "https://auth.x.ai" &&
      u.pathname === "/.well-known/openid-configuration") ||
      (u.origin === "https://docs.x.ai" &&
        (u.pathname === "/build/enterprise" ||
          u.pathname === "/build/enterprise.md")) ||
      (u.origin === "https://raw.githubusercontent.com" &&
        u.pathname ===
          "/xai-org/grok-build/main/crates/codegen/xai-grok-pager/docs/user-guide/02-authentication.md"))
  )
    return;
  if (
    provider === "anthropic" &&
    u.origin === "https://code.claude.com" &&
    [
      "/docs/en/legal-and-compliance",
      "/docs/en/legal-and-compliance.md",
    ].includes(u.pathname)
  )
    return;
  if (compatible.includes(provider)) {
    const origins = {
      moonshot: ["https://platform.kimi.com", "https://www.kimi.com"],
      "moonshot-intl": ["https://platform.kimi.ai"],
      "kimi-code": ["https://www.kimi.com"],
      "ollama-cloud": ["https://docs.ollama.com", "https://ollama.com"],
      google: [
        "https://aistudio.google.com",
        "https://ai.google.dev",
        "https://developers.google.com",
        "https://geminicli.com",
      ],
      openrouter: ["https://openrouter.ai"],
      qwen: ["https://www.alibabacloud.com", "https://docs.qwencloud.com"],
      opencode: ["https://opencode.ai"],
    };
    assert.ok(
      origins[provider].includes(u.origin),
      "Unofficial provider source",
    );
    return;
  }
  const origin = {
    openai: "https://developers.openai.com",
    anthropic: "https://platform.claude.com",
    xai: "https://docs.x.ai",
  }[provider];
  assert.equal(u.origin, origin);
  assert.ok(
    u.pathname.startsWith(
      provider === "openai"
        ? "/api/"
        : provider === "anthropic"
          ? "/docs/en/"
          : "/developers/",
    ),
  );
}
function modelParts(provider, id) {
  if (provider === "anthropic") {
    const [, family, major, minor] = /^claude-([a-z]+)-(\d+)-(\d+)$/.exec(id);
    return { family, generation: [+major, +minor] };
  }
  if (provider === "xai")
    return { family: "grok", generation: id.slice(5).split(".").map(Number) };
  return {
    family: id.split("-").at(-1),
    generation: id.split("-")[1].split(".").map(Number),
  };
}
const tokens = (s) => {
  const m = /([\d,.]+)\s*([MK])?/i.exec(s);
  assert.ok(m, "Token limit unavailable");
  return (
    Number(m[1].replaceAll(",", "")) *
    (m[2]?.toUpperCase() === "M" ? 1e6 : m[2]?.toUpperCase() === "K" ? 1e3 : 1)
  );
};
function nativePolicy(r, m, snapshots) {
  if (r.provider === "anthropic") {
    const overview = snapshots[r.sources.models].body;
    const row = (label) =>
      overview.split("\n").find((s) => s.startsWith("| " + label));
    const api = row("Claude API ID");
    assert.ok(api, "Claude API IDs unavailable");
    const index = api
      .split("|")
      .findIndex((cell) => cell.includes("`" + m.id + "`"));
    assert.ok(index > 0, "Claude identity unavailable");
    const context = row("[Context window]") || row("Context window"),
      output = row("Max output");
    assert.ok(
      context &&
        output &&
        /^\s*Adaptive(?: \(always on\))?\s*$/.test(
          (row("[Thinking]") || row("Thinking") || "").split("|")[index] || "",
        ),
      "Messages limits/thinking changed",
    );
    m.contextTokens = tokens(context.split("|")[index]);
    m.outputTokens = tokens(output.split("|")[index]);
    const tariff = snapshots[r.sources.pricing].body
      .split("\n")
      .find((s) => s.startsWith("| " + m.name + " "));
    assert.ok(tariff, "Claude tariff unavailable");
    const prices = [...tariff.matchAll(/\$([\d.]+)/g)].map((x) =>
      Math.round(Number(x[1]) * 1e6),
    );
    assert.equal(prices.length, 5, "Claude tariff columns changed");
    [m.input, , , m.cached, m.output] = prices;
    assert.ok(
      /structured_outputs|json_schema/.test(
        snapshots[r.sources.contract].body,
      ) && /adaptive/.test(snapshots[r.sources.contract].body),
      "Messages contract changed",
    );
  } else {
    const doc = snapshots[m.source].body;
    assert.ok(
      doc.includes("`" + m.id + "`") &&
        /Structured outputs:\*\* Yes/.test(doc) &&
        /Reasoning efforts[^\n]*`low`/.test(doc),
      "Grok capabilities changed",
    );
    const context = /Context window:\*\* ([\d,]+)/.exec(doc);
    assert.ok(context, "Grok context unavailable");
    m.contextTokens = tokens(context[1]);
    m.outputTokens = m.contextTokens;
    m.billableOutputTokens = m.contextTokens;
    const price = (name) => {
      const row = doc.split("\n").find((s) => s.startsWith("| " + name + " |"));
      assert.ok(row, "Grok tariff unavailable");
      const match = /\$([\d.]+)/.exec(row);
      assert.ok(match);
      return Math.round(Number(match[1]) * 1e6);
    };
    m.input = price("Input");
    m.cached = price("Cached input");
    m.output = price("Output");
    assert.ok(
      /reasoning_tokens/.test(snapshots[r.sources.contract].body) &&
        /max_output_tokens/.test(snapshots[r.sources.contract].body),
      "Responses accounting contract changed",
    );
  }
}

export async function checkProviders(
  r,
  raw,
  { fetcher = fetch, now = Date.now() } = {},
) {
  validateRegistry(r);
  if (r.provider === "local")
    return r.models.some((m) => m.contract)
      ? checkCompatibleModels(r, raw, { fetcher, now })
      : checkLocalModels(r, raw, { fetcher, now });
  if (compatible.includes(r.provider))
    return checkCompatibleModels(r, raw, { fetcher, now });
  const snapshots = {};
  for (const url of new Set([
    ...Object.values(r.sources),
    ...r.models.filter(() => r.provider !== "anthropic").map((m) => m.source),
  ])) {
    // Native documentation publishes its machine-readable page at the official .md link.
    const retrievedFrom =
      r.provider !== "openai" &&
      !url.endsWith(".md") &&
      new URL(url).origin !== "https://auth.x.ai"
        ? url + ".md"
        : url;
    sourceAllowed(r.provider, retrievedFrom);
    let response;
    try {
      response = await fetcher(retrievedFrom, {
        redirect: "error",
        signal: AbortSignal.timeout(15000),
        headers: {
          accept: r.provider === "xai" ? "text/plain, */*" : "text/markdown",
        },
      });
    } catch (error) {
      throw new Error(
        "Official source fetch failed: " +
          url +
          " (" +
          (error.cause?.code || error.name) +
          ")",
      );
    }
    assert.equal(response.status, 200, "Official source unavailable: " + url);
    const reader = response.body.getReader();
    const chunks = [];
    let size = 0;
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        size += value.length;
        assert.ok(size <= 1048576, "Official source too large");
        chunks.push(value);
      }
    } finally {
      await reader.cancel();
    }
    const body = Buffer.concat(chunks).toString("utf8");
    snapshots[url] = { sha256: digest(body), body, retrievedFrom };
  }
  const catalogue = snapshots[r.sources.models].body;
  const listed = [
    ...new Set(
      catalogue.match(
        r.provider === "openai"
          ? /gpt-\d+(?:\.\d+)?-(?:sol|terra|astra)\b/g
          : r.provider === "anthropic"
            ? /claude-(?:haiku|sonnet|opus|fable)-\d+-\d+\b/g
            : /grok-\d+(?:\.\d+)?(?![\w.-])/g,
      ) ?? [],
    ),
  ];
  assert.ok(
    listed.length > 0,
    "Current model catalogue is empty or unrecognized",
  );
  const withdrawn = r.models
    .filter((m) => !listed.includes(m.id))
    .map((m) => m.id);
  const generation = (id) => modelParts(r.provider, id).generation;
  const newerThan = (a, b) => {
    if (r.provider === "xai" && a === "grok-4.20") return false;
    const x = generation(a),
      y = generation(b);
    return x[0] > y[0] || (x[0] === y[0] && (x[1] ?? 0) > (y[1] ?? 0));
  };
  const family = (id) => modelParts(r.provider, id).family;
  const newer = listed.filter((id) =>
    r.models.some((m) => family(m.id) === family(id) && newerThan(id, m.id)),
  );
  const removals = r.models
    .filter(
      (m) =>
        withdrawn.includes(m.id) ||
        newer.some((id) => family(id) === family(m.id)),
    )
    .map((m) => m.id);
  const candidate = structuredClone(r);
  candidate.reviewedAt = Math.floor(now / 86400000) * 86400;
  candidate.expiresAt = candidate.reviewedAt + 30 * 86400;
  candidate.models = candidate.models.filter((m) => !removals.includes(m.id));
  const pricing = snapshots[r.sources.pricing].body;
  for (const m of candidate.models) {
    if (r.provider !== "openai") {
      nativePolicy(r, m, snapshots);
      continue;
    }
    const doc = snapshots[m.source].body;
    assert.ok(
      doc.replaceAll("`", "").includes("Model ID: " + m.id),
      "Model identity changed: " + m.id,
    );
    assert.ok(
      /## Supported features[\s\S]*?- structured_outputs/.test(doc) &&
        /## Supported features[\s\S]*?- streaming/.test(doc) &&
        /\| Responses \| `v1\/responses` \| Supported \|/.test(doc),
      "Adapter capabilities changed: " + m.id,
    );
    const context =
        doc.match(/Context window:\s*([\d,]+)/) ??
        doc.match(/([\d,]+) context window/),
      output =
        doc.match(/Max output:\s*([\d,]+)/) ??
        doc.match(/([\d,]+) max output tokens/);
    assert.ok(context && output, "Model limits unavailable: " + m.id);
    m.contextTokens = Number(context[1].replaceAll(",", ""));
    m.outputTokens = Number(output[1].replaceAll(",", ""));
    const row = pricing
      .split("\n")
      .find((l) => l.startsWith("| " + m.id + " |"));
    assert.ok(row, "Standard tariff unavailable: " + m.id);
    const prices = [...row.matchAll(/\$([\d.]+)/g)].map((x) =>
      Math.round(Number(x[1]) * 1000000),
    );
    assert.ok(prices.length >= 3, "Standard tariff malformed: " + m.id);
    [m.input, m.output, m.cached] = prices;
  }
  const sources = Object.fromEntries(
    Object.entries(snapshots).map(([url, s]) => [
      url,
      {
        sha256: s.sha256,
        retrievedFrom: s.retrievedFrom,
        changed: r.sourceHashes?.[url] !== s.sha256,
      },
    ]),
  );
  candidate.sourceHashes = Object.fromEntries(
    Object.entries(sources).map(([url, s]) => [url, s.sha256]),
  );
  return {
    version: 1,
    provider: r.provider,
    policy: r.policy,
    beforeSHA256: digest(raw),
    checkedAt: Math.floor(now / 1000),
    status:
      newer.length || withdrawn.length
        ? "adapter-review-required"
        : "review-required",
    newModelIDs: newer,
    remove: removals,
    sources,
    candidateRegistry: candidate,
  };
}
// Different documentation formats and currencies need explicit model/tariff
// review. Source refresh must never renew a compiled policy merely because a
// page still mentions a model ID. All providers use this same proposal command.
export async function checkCompatibleModels(
  r,
  raw,
  { fetcher = fetch, now = Date.now() } = {},
) {
  validateRegistry(r);
  const sources = {};
  for (const url of new Set([
    ...Object.values(r.sources),
    ...r.models.map((m) => m.source),
    ...r.models.map((m) => m.contract).filter(Boolean),
  ])) {
    sourceAllowed(r.provider, url);
    const response = await fetcher(url, {
      redirect: "error",
      signal: AbortSignal.timeout(10000),
      headers: {
        accept: "text/html,text/markdown,application/json",
        "accept-language": "en-US,en;q=0.9",
      },
    });
    assert.equal(response.status, 200, "Official source unavailable: " + url);
    const reader = response.body.getReader();
    const chunks = [];
    let size = 0;
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        size += value.length;
        assert.ok(size <= 1048576, "Official source too large");
        chunks.push(value);
      }
    } finally {
      await reader.cancel();
    }
    const body = Buffer.concat(chunks).toString("utf8"),
      sha256 = digest(body);
    assert.ok(body.trim().length, "Empty official source");
    sources[url] = {
      sha256,
      retrievedFrom: url,
      changed: r.sourceHashes?.[url] !== sha256,
    };
  }
  return {
    version: 1,
    provider: r.provider,
    policy: r.policy,
    beforeSHA256: digest(raw),
    checkedAt: Math.floor(now / 1000),
    status: "manual-policy-review-required",
    newModelIDs: [],
    remove: [],
    sources,
    candidateRegistry: structuredClone(r),
  };
}

export async function checkLocalModels(
  r,
  raw,
  { fetcher = fetch, now = Date.now() } = {},
) {
  validateRegistry(r);
  const snapshots = {};
  for (const url of new Set([
    ...Object.values(r.sources),
    ...r.models.map((m) => m.source),
  ])) {
    sourceAllowed("local", url);
    const response = await fetcher(url, {
      redirect: "error",
      signal: AbortSignal.timeout(10000),
      headers: { accept: "text/html,text/markdown" },
    });
    assert.equal(response.status, 200, "Local model source unavailable");
    const reader = response.body.getReader();
    const parts = [];
    let size = 0;
    try {
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        size += value.length;
        assert.ok(size <= 1048576, "Local model source too large");
        parts.push(value);
      }
    } finally {
      await reader.cancel();
    }
    const body = Buffer.concat(parts).toString("utf8");
    snapshots[url] = { body, sha256: digest(body), retrievedFrom: url };
  }
  const doc = snapshots[r.sources.discovery].body;
  assert.ok(
    doc.includes("/v1/responses") &&
      doc.includes("/v1/models") &&
      /streaming/i.test(doc),
    "Local adapter contract changed",
  );
  const catalogue = snapshots[r.sources.models].body;
  const newer = [
    ...new Set(snapshots[r.sources.families].body.match(/gemma\d+/g) ?? []),
  ].filter((id) =>
    r.models.some(
      (m) => Number(id.slice(5)) > Number(m.id.match(/^gemma(\d+)/)[1]),
    ),
  );
  const removals = r.models
    .filter((m) => !catalogue.includes(m.id) || newer.length)
    .map((m) => m.id);
  const candidate = structuredClone(r);
  candidate.reviewedAt = Math.floor(now / 86400000) * 86400;
  candidate.expiresAt = candidate.reviewedAt + 30 * 86400;
  candidate.models = candidate.models.filter((m) => !removals.includes(m.id));
  for (const m of candidate.models) {
    assert.ok(
      snapshots[m.source].body.includes(m.id),
      "Local model identity changed",
    );
    // Never invent a remote API price or increase installed-server limits.
    assert.equal(m.input, 0);
    assert.equal(m.output, 0);
    assert.equal(m.cached, 0);
  }
  const sources = Object.fromEntries(
    Object.entries(snapshots).map(([url, s]) => [
      url,
      {
        sha256: s.sha256,
        retrievedFrom: s.retrievedFrom,
        changed: r.sourceHashes?.[url] !== s.sha256,
      },
    ]),
  );
  candidate.sourceHashes = Object.fromEntries(
    Object.entries(sources).map(([url, s]) => [url, s.sha256]),
  );
  return {
    version: 1,
    provider: "local",
    policy: r.policy,
    beforeSHA256: digest(raw),
    checkedAt: Math.floor(now / 1000),
    status:
      newer.length || removals.length
        ? "adapter-review-required"
        : "review-required",
    newModelIDs: newer,
    remove: removals,
    sources,
    candidateRegistry: candidate,
  };
}
export async function applyReviewed(proposal, raw) {
  assert.equal(proposal.version, 1);
  assert.equal(
    proposal.beforeSHA256,
    digest(raw),
    "Registry changed since review",
  );
  assert.equal(proposal.status, "review-required");
  assert.equal(
    proposal.newModelIDs.length,
    0,
    "New models need adapter review",
  );
  assert.ok(
    Math.abs(Date.now() / 1000 - proposal.checkedAt) < 86400,
    "Source review expired",
  );
  validateRegistry(proposal.candidateRegistry);
  return JSON.stringify(proposal.candidateRegistry, null, 2) + "\n";
}
const registryPaths = {
  openai: "internal/providers/provider_models.json",
  anthropic: "internal/providers/provider_anthropic.json",
  xai: "internal/providers/provider_xai.json",
  local: "internal/providers/provider_local.json",
  moonshot: "internal/providers/provider_moonshot.json",
  "moonshot-intl": "internal/providers/provider_moonshot_intl.json",
  "kimi-code": "internal/providers/provider_kimi_code.json",
  "ollama-cloud": "internal/providers/provider_ollama_cloud.json",
  google: "internal/providers/provider_google.json",
  openrouter: "internal/providers/provider_openrouter.json",
  qwen: "internal/providers/provider_qwen.json",
  opencode: "internal/providers/provider_opencode.json",
};
async function main() {
  const records = await Promise.all(
    Object.entries(registryPaths).map(async ([provider, file]) => {
      const raw = await readFile(path.resolve(file), "utf8");
      return { provider, file, raw, r: JSON.parse(raw) };
    }),
  );
  if (process.argv[2] === "--apply-reviewed") {
    const proposal = JSON.parse(await readFile(process.argv[3], "utf8"));
    const proposals = proposal.providers || [proposal];
    assert.equal(
      new Set(proposals.map((p) => p.provider)).size,
      proposals.length,
    );
    const edits = [];
    // Validate the whole review against current source before any source write.
    for (const p of proposals) {
      const record = records.find((r) => r.provider === p.provider);
      assert.ok(record, "Unknown provider");
      assert.equal(p.candidateRegistry.provider, record.provider);
      edits.push({
        file: record.file,
        next: await applyReviewed(p, record.raw),
      });
    }
    for (const edit of edits)
      await writeFile(path.resolve(edit.file), edit.next, { mode: 0o644 });
    process.stdout.write(
      "Provider registries updated locally. Review the diff and affected checks before delivery.\n",
    );
    return;
  }
  assert.ok(
    process.argv.length === 2 || process.argv[2] === "--check",
    "Use --check or --apply-reviewed <proposal>",
  );
  const providers = [];
  for (const record of records)
    providers.push(await checkProviders(record.r, record.raw));
  const proposal = { version: 1, providers };
  const out = path.resolve(
    ".evidence/provider-models/provider-update-proposal.json",
  );
  await mkdir(path.dirname(out), { recursive: true });
  await writeFile(out, JSON.stringify(proposal, null, 2) + "\n", {
    mode: 0o600,
  });
  process.stdout.write(
    JSON.stringify({
      proposal: out,
      providers: providers.map(({ provider, status, newModelIDs, remove }) => ({
        provider,
        status,
        newModelIDs,
        remove,
      })),
    }) + "\n",
  );
}

if (
  process.argv[1] &&
  path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
) {
  main().catch((error) => {
    process.stderr.write(
      "Provider check refused: " +
        String(error.message).replace(/\s+/g, " ").slice(0, 512) +
        "\n",
    );
    process.exitCode = 1;
  });
}
