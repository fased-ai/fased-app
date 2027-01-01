import { describe, expect, it } from "vitest";
import {
  hubSyncNotice,
  buildGitHubHubSubmissionUrl,
  buildPlotPolyline,
  buildStrategyTaskDraft,
  formatSignedHubPackageJson,
  hubTrustTierBadge,
  installHubPackage,
  intervalToSeconds,
  isIndicatorHubPackage,
  isIndicatorScript,
  isLocalCollisionError,
  isStrategyHubPackage,
  listInstalledHubWenCurves,
  MAX_SCRIPT_IMPORT_BYTES,
  parseScriptBundle,
  parseTaskFlowMeta,
  serializeScriptBundle,
} from "./hub-library";

describe("hub-library helpers", () => {
  it("distinguishes local Paper replay checks from publisher claims", async () => {
    const { createElement: h } = await import("react");
    const { renderToStaticMarkup } = await import("react-dom/server");
    const { UIProvider } = await import("./ui-preferences");
    const { HubCapabilityBadges } =
      await import("./components/trade/HubRegistryControls");
    function badges(status?: string, verified = true) {
      const pkg = {
        id: "flow",
        name: "Sample",
        version: "1",
        kind: "task_flow",
        authorPubKeyHex: "author",
        payloadSha256: "hash",
        signatureHex: "sig",
        createdAt: 1,
        installed: false,
        verified,
        payload: JSON.stringify({
          paperReplay: { status: "ready_for_review" },
          proofReceipts: { paperJournal: { anonymized: true } },
        }),
        paperReplay: status
          ? { status, reason: "untrusted reason" }
          : undefined,
      };
      expect(JSON.parse(formatSignedHubPackageJson(pkg))).not.toHaveProperty(
        "paperReplay",
      );
      return renderToStaticMarkup(
        h(UIProvider, {
          children: h(HubCapabilityBadges, { pkg, compact: true }),
        }),
      );
    }
    expect(badges("setup_required")).toContain("Paper replay · Setup required");
    expect(badges("unsupported")).toContain("Paper replay · Unsupported");
    expect(badges("ready_for_review")).toContain(
      "Paper replay · Ready for review",
    );
    expect(badges("ready_for_review")).not.toContain("untrusted reason");
    expect(badges("ready_for_review", false)).not.toContain("Ready for review");
    expect(badges()).not.toContain("Ready for review");
    expect(badges("future_status")).not.toContain("Ready for review");
  });
  it("classifies indicator vs strategy scripts and Hub packages cleanly", () => {
    expect(isIndicatorScript({ category: "indicator" })).toBe(true);
    expect(isIndicatorScript({ category: "trend" })).toBe(false);

    const indPkg = {
      kind: "fasedscript",
      category: "indicator",
      payload: 'plot("Basis", vwap(), "accent", "overlay");',
    };
    const plotOnlyPkg = {
      kind: "fasedscript",
      category: "custom",
      payload: 'const a = ema(close, 8); plot("A", a, "accent", "overlay");',
    };
    const stratPkg = {
      kind: "fasedscript",
      category: "trend",
      payload:
        "const f = ema(close, 8); strategy({ long: crossover(f, close) });",
    };
    const flowPkg = {
      kind: "task_flow",
      category: "trading",
      payload: '{"name":"Flow"}',
    };

    expect(isIndicatorHubPackage(indPkg)).toBe(true);
    expect(isStrategyHubPackage(indPkg)).toBe(false);

    expect(isIndicatorHubPackage(plotOnlyPkg)).toBe(true);
    expect(isStrategyHubPackage(plotOnlyPkg)).toBe(false);

    expect(isIndicatorHubPackage(stratPkg)).toBe(false);
    expect(isStrategyHubPackage(stratPkg)).toBe(true);

    expect(isIndicatorHubPackage(flowPkg)).toBe(false);
    expect(isStrategyHubPackage(flowPkg)).toBe(true);
  });

  it("round-trips serialized script JSON bundles and rejects malformed inputs", () => {
    const raw = serializeScriptBundle({
      id: "My Custom Indicator",
      name: "VWAP Ribbon",
      category: "indicator",
      description: "Band check",
      source: 'plot("V", vwap(), "accent", "overlay");',
    });
    const parsed = parseScriptBundle(raw);
    expect(parsed).toEqual({
      id: "my-custom-indicator",
      name: "VWAP Ribbon",
      category: "indicator",
      description: "Band check",
      source: 'plot("V", vwap(), "accent", "overlay");',
    });

    expect(() => parseScriptBundle("")).toThrow(/empty/i);
    expect(() => parseScriptBundle("not-json")).toThrow(/Invalid JSON/i);
    expect(() =>
      parseScriptBundle(JSON.stringify({ schema: "unknown/2", source: "x" })),
    ).toThrow(/Unsupported/);
    expect(() =>
      parseScriptBundle(JSON.stringify({ name: "No source", source: "   " })),
    ).toThrow(/non-empty source/i);
    expect(() => parseScriptBundle("a".repeat(65 * 1024))).toThrow(/64 KiB/i);
  });

  it("renders SVG polylines across nulls and flat series", () => {
    expect(buildPlotPolyline([], 200, 60)).toBe("");
    expect(buildPlotPolyline([null, null], 200, 60)).toBe("");
    expect(buildPlotPolyline([null, 42], 200, 60)).toBe("0,30.0 200.0,30.0");
    expect(buildPlotPolyline([10, 10, 10], 200, 60)).toBe(
      "0.0,30.0 100.0,30.0 200.0,30.0",
    );
    const poly = buildPlotPolyline([null, 10, 20], 200, 60);
    expect(poly.split(" ").length).toBe(2);
    expect(poly).toContain("100.0,56.0");
    expect(poly).toContain("200.0,4.0");
  });

  it("builds Tasks workflow drafts bound to FasedScript IDs", () => {
    expect(intervalToSeconds("15m")).toBe(900);
    expect(intervalToSeconds("4h")).toBe(14400);
    const draft = buildStrategyTaskDraft({
      scriptId: "ema-rsi-trend",
      scriptName: "EMA + RSI Momentum",
      venue: "hyperliquid",
      symbol: "btc",
      interval: "1h",
    });
    expect(draft).toMatchObject({
      name: "EMA + RSI Momentum · BTC",
      goalDomain: "trading",
      scheduleKind: "interval",
      intervalSec: 3600,
      venue: "hyperliquid",
      symbol: "BTC",
      scriptId: "ema-rsi-trend",
      strategyId: "ema-rsi-trend",
      execMode: "hybrid",
      approvalPolicy: "semi_auto",
    });
  });

  it("formats signed Hub packages and GitHub PR submission URLs cleanly", () => {
    const pkg = {
      id: "hub-vwap-sigma-bands",
      name: "VWAP Sigma Volatility Bands",
      kind: "fasedscript",
      version: "1.0.0",
      authorPubKeyHex: "abcdef0123456789",
      authorName: "Chart Quant",
      description: "Band check",
      category: "indicator",
      verified4Gate: true,
      payload: 'plot("V", vwap(), "accent", "overlay");',
      payloadSha256: "deadbeef",
      signatureHex: "cafebabe",
      verified: true,
      installed: false,
      createdAt: 1796000000,
    };
    const jsonText = formatSignedHubPackageJson(pkg);
    const parsed = JSON.parse(jsonText) as Record<string, unknown>;
    expect(parsed.signatureHex).toBe("cafebabe");
    expect(parsed.authorPubKeyHex).toBe("abcdef0123456789");

    const prUrl = buildGitHubHubSubmissionUrl(pkg);
    expect(prUrl).toContain("github.com/fased-ai/fased-hub/new/main");
    expect(prUrl).toContain("packages%2Fscripts%2Fhub-vwap-sigma-bands.json");
  });

  it("classifies Hub trust tiers accurately and includes maintainer countersignatures in JSON", () => {
    const t = (k: string) => k;
    expect(hubTrustTierBadge({ trustTier: "builtin" }, t)).toEqual({
      label: "Built-in",
      tone: "builtin",
    });
    expect(hubTrustTierBadge({ trustTier: "maintainer_verified" }, t)).toEqual({
      label: "Maintainer-verified",
      tone: "verified",
    });
    expect(hubTrustTierBadge({ trustTier: "self_signed" }, t)).toEqual({
      label: "Self-signed",
      tone: "self",
    });

    const jsonText = formatSignedHubPackageJson({
      id: "fased-alpha",
      name: "Alpha",
      kind: "fasedscript",
      version: "1.0.0",
      authorPubKeyHex: "aa11",
      maintainerPubKeyHex: "bb22",
      maintainerSignatureHex: "cc33",
      payload: "plot('A', close, 'accent', 'overlay');",
      payloadSha256: "dd44",
      signatureHex: "ee55",
      verified: true,
      installed: false,
      createdAt: 1796000000,
    });
    const parsed = JSON.parse(jsonText) as Record<string, unknown>;
    expect(parsed.maintainerPubKeyHex).toBe("bb22");
    expect(parsed.maintainerSignatureHex).toBe("cc33");
  });

  it("parses task_flow capabilities, binding slots, forkedFrom lineage, and paper proofs", () => {
    expect(
      parseTaskFlowMeta({ kind: "fasedscript", payload: "{}" }),
    ).toBeNull();
    const meta = parseTaskFlowMeta({
      kind: "task_flow",
      payload: JSON.stringify({
        venue: "hyperliquid",
        symbol: "BTC",
        constraints: { maxSpendUsd: 250, dailyLossCapUsd: 100 },
        requires: {
          venues: ["hyperliquid", "polymarket"],
          feeds: ["news_wire", "prediction_odds"],
          ai: "optional",
        },
        capabilities: {
          usesAi: true,
          deterministicOnly: false,
          venues: ["hyperliquid", "polymarket"],
          nodeCount: 5,
          requiresRuleAudit: true,
          hasStoryRiskCap: true,
        },
        forkedFrom: {
          packageId: "wf-news-macro-hl-poly-hedge",
          version: "1.0.0",
          sha256: "abc123",
          author: "Fased Desk",
        },
        proofReceipts: {
          paperJournal: {
            windowDays: 14,
            tradeCount: 12,
            winRatePct: 66.7,
            netPnlUsd: 420.5,
            profitFactor: 2.1,
            anonymized: true,
            generatedAt: 1796000000,
          },
        },
      }),
    });
    expect(meta).not.toBeNull();
    expect(meta?.venue).toBe("hyperliquid");
    expect(meta?.symbol).toBe("BTC");
    expect(meta?.maxSpendUsd).toBe(250);
    expect(meta?.dailyLossCapUsd).toBe(100);
    expect(meta?.capabilities?.requiresRuleAudit).toBe(true);
    expect(meta?.forkedFrom?.packageId).toBe("wf-news-macro-hl-poly-hedge");
    expect(meta?.proofReceipts?.paperJournal?.tradeCount).toBe(12);
  });

  it("pins version, payloadSha256, and collision flags on installHubPackage", async () => {
    const calls: Array<{ path: string; method?: string; body?: unknown }> = [];
    const mockCore = {
      request: async <T>(path: string, method?: string, body?: unknown) => {
        calls.push({ path, method, body });
        return { id: "pkg-1" } as T;
      },
    };

    await installHubPackage(mockCore, "pkg-1", {
      version: "1.2.0",
      payloadSha256: "a".repeat(64),
      installAsCopy: true,
      bindings: { venue: "hyperliquid", symbol: "sol", maxSpendUsd: 100 },
    });
    expect(calls[0]).toEqual({
      path: "hub/install",
      method: "POST",
      body: {
        id: "pkg-1",
        version: "1.2.0",
        payloadSha256: "a".repeat(64),
        installAsCopy: true,
        bindings: { venue: "hyperliquid", symbol: "SOL", maxSpendUsd: 100 },
      },
    });

    await installHubPackage(mockCore, "pkg-2", {
      venue: "solana",
      symbol: "jup",
    });
    expect(calls[1]?.body).toEqual({
      id: "pkg-2",
      bindings: { venue: "solana", symbol: "JUP" },
    });

    expect(MAX_SCRIPT_IMPORT_BYTES).toBe(64 * 1024);
    expect(
      isLocalCollisionError(
        new Error('local collision: local script "x" already exists'),
      ),
    ).toBe(true);
    expect(isLocalCollisionError(new Error("network timeout"))).toBe(false);
  });

  it("fetches installed WEN curves from hub/wen-curves", async () => {
    const calls: string[] = [];
    const mockCore = {
      request: async <T>(path: string) => {
        calls.push(path);
        return {
          count: 1,
          curves: [
            {
              hubPackageId: "fased-wen-volatility-curve",
              name: "WEN Balanced Volatility Curve",
              preset: "balanced",
              weights: [10, 22, 36, 22, 10],
            },
          ],
        } as T;
      },
    };
    const res = await listInstalledHubWenCurves(mockCore);
    expect(calls).toEqual(["hub/wen-curves"]);
    expect(res.count).toBe(1);
    expect(res.curves[0]?.weights).toEqual([10, 22, 36, 22, 10]);
  });
});

it("includes desk blueprints only in the strategy Hub alongside flows and strategies", () => {
  const desk = { kind: "desk_blueprint", payload: "{}" } as const;
  expect(isStrategyHubPackage(desk)).toBe(true);
  expect(isIndicatorHubPackage(desk)).toBe(false);
  for (const kind of ["watchlist_pack", "wen_curve", "skill"] as const) {
    expect(isStrategyHubPackage({ ...desk, kind })).toBe(false);
  }
});

it("distinguishes new packages from refreshed and cached Hub entries", () => {
  const t = (key: string) => key;
  const res = { mode: "github", added: 0, packages: Array(508) };
  expect(hubSyncNotice(res, t)).toBe("0 new · 508 total");
  expect(hubSyncNotice({ ...res, added: 258 }, t)).toBe("258 new · 508 total");
  expect(hubSyncNotice({ ...res, mode: "github_offline" }, t)).toBe(
    "Hub cached: 508",
  );
  expect(hubSyncNotice({ ...res, added: undefined }, t)).toBe("508 total");
});
