import { readFileSync, readdirSync } from "node:fs";
import { describe, expect, it } from "vitest";
import {
  taskAccessStatus,
  taskAccessSummary,
  type TaskPermission,
} from "./tasks";
import { compileCatalog, dictionaries } from "./ui-language-catalog";

function extractPlaceholders(text: string): string {
  return [...text.matchAll(/\{(\w+)\}/g)]
    .map((m) => m[1])
    .sort()
    .join(",");
}

describe("UI translation catalog hygiene", () => {
  it("ships all five dictionaries with the same keys and placeholders", () => {
    const keys = Object.keys(dictionaries.ru).sort();
    expect(keys.length).toBeGreaterThanOrEqual(4469);
    expect(Object.keys(dictionaries).sort()).toEqual([
      "es",
      "ko",
      "ru",
      "tr",
      "zh",
    ]);
    for (const dictionary of Object.values(dictionaries)) {
      expect(Object.keys(dictionary).sort()).toEqual(keys);
      const invalid = keys.filter(
        (k) =>
          !dictionary[k]?.trim() ||
          extractPlaceholders(k) !== extractPlaceholders(dictionary[k]),
      );
      expect(invalid).toEqual([]);
    }
  });

  it("translates Task access reasons and deadlines shown in connection reviews", () => {
    const job: TaskPermission = {
      id: "t",
      name: "News",
      status: "active",
      approvalPolicy: "manual",
      effectiveUntil: 1,
    };
    const check = (key: string) => {
      expect.soft(dictionaries.ru[key], key).toBeTruthy();
      return key;
    };
    for (const blockedBy of [
      "sharing expiry",
      "task expiry",
      "sharing",
      "model",
      "task",
      "grant",
    ])
      taskAccessSummary({ ...job, blockedBy }, check);
    check(taskAccessStatus(job));
    taskAccessSummary({ ...job, limit: "sharing" }, check);
    taskAccessSummary(
      { ...job, status: "draft", startUntil: 1, limit: "start" },
      check,
    );
    for (const status of [
      "draft",
      "paused",
      "completed",
      "stopped",
      "killed",
      "error",
    ] as const)
      taskAccessSummary({ ...job, status }, check);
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
      "components/wallets/ClusterRecoveryModal.tsx",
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

    for (const rel of activeCoreFiles) {
      const txt = readFileSync(new URL(rel, import.meta.url), "utf8");
      const re = /\b(?:t|uiText)\(\s*"((?:[^"\\]|\\.)+)"/g;
      let m: RegExpExecArray | null;
      while ((m = re.exec(txt)) !== null) {
        const key = JSON.parse(`"${m[1]}"`) as string;
        for (const [lang, values] of Object.entries(dictionaries)) {
          if (!Object.hasOwn(values, key))
            missing.push(`${rel} (${lang}): ${JSON.stringify(key)}`);
        }
      }
    }
    expect(missing).toEqual([]);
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

it("rejects duplicate, incomplete or inconsistent translations at build time", () => {
  const record = "K\ta\tb\tc\td\te";
  expect(() => compileCatalog(record + "\n" + record)).toThrow(/duplicate/i);
  expect(() => compileCatalog("K\ta\tb\tc\td")).toThrow();
  expect(() => compileCatalog(record + "\tmore")).toThrow();
  expect(() => compileCatalog("K\ta\tb\t \td\te")).toThrow();
  expect(() => compileCatalog("K {n}\ta\tb\tc\td\te")).toThrow();
});
