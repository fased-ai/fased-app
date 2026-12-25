import { readFileSync, readdirSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { catalog, trCatalog } from "./ui-language-catalog";

const sourceFiles = [
  "ui-language-pages.ts",
  "ui-language-onchain.ts",
  "ui-language-priority.ts",
  "ui-language-catalog.ts",
  "ui-language-mine.ts",
] as const;

function extractPlaceholders(text: string): string {
  return [...text.matchAll(/\{(\w+)\}/g)]
    .map((m) => m[1])
    .sort()
    .join(",");
}

function parseTopLevelKeys(file: string): { key: string; line: number }[] {
  const lines = readFileSync(new URL(file, import.meta.url), "utf8").split(
    "\n",
  );
  const found: { key: string; line: number }[] = [];
  for (let i = 0; i < lines.length; i++) {
    const m =
      /^  (?:"((?:[^"\\]|\\.)+)"|([A-Za-z_][A-Za-z0-9_]*)):(?:\s|$)/.exec(
        lines[i],
      );
    if (!m) continue;
    const key = m[1] !== undefined ? (JSON.parse(`"${m[1]}"`) as string) : m[2];
    found.push({ key, line: i + 1 });
  }
  return found;
}

describe("UI translation catalog hygiene", () => {
  it("contains zero duplicate keys across translation modules", () => {
    const seen = new Map<string, string>();
    const duplicates: string[] = [];
    for (const file of sourceFiles) {
      for (const { key, line } of parseTopLevelKeys(file)) {
        const prev = seen.get(key);
        if (prev) {
          duplicates.push(`${JSON.stringify(key)}: ${prev} & ${file}:${line}`);
        } else {
          seen.set(key, `${file}:${line}`);
        }
      }
    }
    expect(duplicates).toEqual([]);
  });

  it("provides four non-empty translations with matching placeholders for every key", () => {
    const badTuples: string[] = [];
    const placeholderMismatches: string[] = [];
    for (const [key, row] of Object.entries(catalog)) {
      if (!Array.isArray(row) || row.length !== 4) {
        badTuples.push(`${key}: expected length 4`);
        continue;
      }
      const expected = extractPlaceholders(key);
      for (let i = 0; i < 4; i++) {
        if (typeof row[i] !== "string" || row[i].trim().length === 0) {
          badTuples.push(`${key}[${i}]: empty translation`);
        }
        const actual = extractPlaceholders(row[i]);
        if (actual !== expected) {
          placeholderMismatches.push(
            `${key}[${i}]: expected {${expected}} got {${actual}}`,
          );
        }
      }
    }
    expect(badTuples).toEqual([]);
    expect(placeholderMismatches).toEqual([]);
  });

  it("provides complete Turkish (tr) translations with matching placeholders for every key", () => {
    const missingTr: string[] = [];
    const emptyTr: string[] = [];
    const trPlaceholders: string[] = [];
    for (const key of Object.keys(catalog)) {
      if (!Object.hasOwn(trCatalog, key)) {
        missingTr.push(key);
        continue;
      }
      const trVal = trCatalog[key];
      if (typeof trVal !== "string" || trVal.trim().length === 0) {
        emptyTr.push(key);
        continue;
      }
      const expected = extractPlaceholders(key);
      const actual = extractPlaceholders(trVal);
      if (actual !== expected) {
        trPlaceholders.push(`${key}: expected {${expected}} got {${actual}}`);
      }
    }
    expect(missingTr).toEqual([]);
    expect(emptyTr).toEqual([]);
    expect(trPlaceholders).toEqual([]);
  });

  it("has zero missing translation keys across active Core UI components", () => {
    const activeCoreFiles = [
      "App.tsx",
      "use-workspace-layout.ts",
      "components/chat/ChatToolbar.tsx",
      "components/chat/useChatComposer.tsx",
      "components/chat/useChatSession.tsx",
      ...[
        "overview",
        "trade",
        "tasks",
        "news",
        "wallets",
        "ai-connection",
      ].flatMap((area) => {
        const dir = "pages/" + area + "/";
        return readdirSync(new URL(dir, import.meta.url))
          .filter((name) => /\.tsx?$/.test(name) && !name.includes(".test."))
          .map((name) => dir + name);
      }),
      "components/AddProviderWizard.tsx",
      "components/AgentVisualBlock.tsx",
      "components/chat/ChatApprovalCard.tsx",
      "components/chat/SchedulePrompt.tsx",
      "components/chat/ChatComposer.tsx",
      "components/chat/ChatMessageList.tsx",
      "components/chat/ChatWorkspace.tsx",
      "components/AgentRulesMemoryPanel.tsx",
      "components/AgentUsagePanel.tsx",
      "components/ApplicationUpdatesPanel.tsx",
      "components/LocalMcpAccessSection.tsx",
      "components/CoreGate.tsx",
      "components/ErrorBoundary.tsx",
      "components/CLISetup.tsx",
      "pages/ProviderModelsPanel.tsx",
      "components/InstanceConnection.tsx",
      "components/IntegrationsPanel.tsx",
      "components/NotificationsPanel.tsx",
      "components/RemoteDevices.tsx",
      "components/SettingsModal.tsx",
      "components/ShellNavigation.tsx",
      "components/ShellWalletSummary.tsx",
      "components/SystemAdminPanel.tsx",
      "components/SystemBackupRestoreModal.tsx",
      "components/UpdateStatusPanel.tsx",
      "components/automation/EventTriggersPanel.tsx",
      "components/automation/TriggerEditorModal.tsx",
      "pages/Overview.tsx",
      "pages/TaskComposerModal.tsx",
      "pages/tasks/useTaskComposer.ts",
      "pages/tasks/ComposerExecution.tsx",
      "pages/TaskLibraryModal.tsx",
      "pages/TaskRunInspector.tsx",
      "pages/TasksWorkspace.tsx",
      "pages/TaskWorkflowView.tsx",
      "components/tasks/TaskListSidebar.tsx",
      "components/tasks/VisualFlowCanvas.tsx",
      "components/tasks/ReflectionPanel.tsx",
      "pages/TradeWorkspace.tsx",
      "pages/trade/TradeTelemetry.tsx",
      "pages/trade/TradePanes.tsx",
      "pages/trade/useTradeWorkspace.ts",
      "pages/StrategiesWorkspace.tsx",
      "pages/JournalWorkspace.tsx",
      "pages/NewsWorkspace.tsx",
      "components/news/NewsFilterRail.tsx",
      "components/news/NewsReaderPane.tsx",
      "components/news/NewsCommandTerminal.tsx",
      "components/news/NewsPaneControls.tsx",
      "components/news/NewsSignalPanes.tsx",
      "components/news/NewsResearchPane.tsx",
      "components/tasks/WorkflowNodeInspector.tsx",
      "components/trade/TradeActivityPanes.tsx",
      "components/trade/TradeIntelPanes.tsx",
      "components/terminal/WorkspaceWirePane.tsx",
      "components/trade/JournalEntryDrawer.tsx",
      "components/trade/TradeDrawdownPane.tsx",
      "components/trade/StrategyStudies.tsx",
      "components/news/NewsWatchlistPane.tsx",
      "components/news/NewsWirePane.tsx",
      "components/news/useNewsDesk.tsx",
      "components/news/useNewsMarkets.tsx",
      "components/news/NewsDataHubExtras.tsx",
      "components/trade/ChartCopilotPanel.tsx",
      "components/trade/ChartDrawingRail.tsx",
      "components/trade/ChartTile.tsx",
      "components/trade/ChartDrawingEditor.tsx",
      "components/trade/ChartReplayControls.tsx",
      "components/trade/useChartDepth.ts",
      "components/trade/useChartDrawing.ts",
      "components/trade/useChartSeries.ts",
      "components/trade/HistoricalUploadModal.tsx",
      "components/trade/MarketPickerPopover.tsx",
      "components/trade/OrderExecutionWidget.tsx",
      "components/trade/PositionSizerModal.tsx",
      "components/trade/OrderflowPane.tsx",
      "components/trade/FootprintCanvas.tsx",
      "components/trade/OrderflowAnalyticsTabs.tsx",
      "components/trade/PositionsWidget.tsx",
      "components/trade/pr5c2-helpers.ts",
      "components/trade/TradeHeaderBar.tsx",
      "components/trade/TradeIndicatorsTab.tsx",
      "components/trade/TradeJournalTab.tsx",
      "components/trade/TradeRightDock.tsx",
      "components/trade/TradeRightDockPanels.tsx",
      "components/trade/TradeStrategiesTab.tsx",
      "components/trade/TradeTerminalGrid.tsx",
      "components/trade/TradeWorkspaceMenu.tsx",
      "components/trade/WatchlistPanel.tsx",
      "pages/MineWorkspace.tsx",
      "pages/MineAllocationCurve.tsx",
      "pages/mine/MineLeftRail.tsx",
      "pages/mine/MineComposer.tsx",
      "pages/mine/MineScheduleGrid.tsx",
      "pages/mine/MineMarketChart.tsx",
      "pages/mine/MineRecordsPanel.tsx",
      "pages/mine/MineStakePage.tsx",
      "pages/mine/MineFcodStakingPanel.tsx",
      "pages/mine/MinePortfolioPage.tsx",
      "pages/mine/MineAssetsPage.tsx",
      "pages/mine/MineStrategiesPage.tsx",
      "pages/mine/MineStrategyPipeline.tsx",
      "pages/mine/MineTradingJournal.tsx",
      "pages/mine/MineShareCardModal.tsx",
      "pages/mine/MineTechnicalsView.tsx",
    ];
    const missing: string[] = [];
    const missingTr: string[] = [];
    for (const rel of activeCoreFiles) {
      const txt = readFileSync(new URL(rel, import.meta.url), "utf8");
      const re = /\b(?:t|uiText)\(\s*"((?:[^"\\]|\\.)+)"/g;
      let m: RegExpExecArray | null;
      while ((m = re.exec(txt)) !== null) {
        const key = JSON.parse(`"${m[1]}"`) as string;
        if (!Object.hasOwn(catalog, key)) {
          missing.push(`${rel}: ${JSON.stringify(key)}`);
        }
        if (!Object.hasOwn(trCatalog, key)) {
          missingTr.push(`${rel}: ${JSON.stringify(key)}`);
        }
      }
    }
    expect(missing).toEqual([]);
    expect(missingTr).toEqual([]);
  });
});

it("keeps one owner for allocation labels, reader controls and script downloads", () => {
  for (const [files, key] of [
    [
      [
        "wallets/WalletOverviewTab",
        "wallets/WalletPortfolioTab",
        "wallets/WalletDonutChart",
      ],
      "const usedPct =",
    ],
    [
      ["news/NewsReaderPane", "news/NewsWirePane", "news/NewsVisualAtoms"],
      'className="nws-reader-view-seg is-icon-seg"',
    ],
    [
      [
        "trade/TradeIndicatorsTab",
        "trade/TradeStrategiesTab",
        "../hub-library",
      ],
      ".fasedscript.json`",
    ],
  ] as const) {
    const hits = files.flatMap((file) =>
      readFileSync(
        new URL(
          "./components/" + file + (file.startsWith("..") ? ".ts" : ".tsx"),
          import.meta.url,
        ),
        "utf8",
      )
        .split(key)
        .slice(1),
    );
    expect.soft(hits.length, key).toBe(1);
  }
});
