import {
  TRIGGER_DRAFT_KEY,
  type AutomationControlState,
} from "../../automation";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { type ParsedTaskDraft } from "../../agents-v2";
import { type HubPackage } from "../../hub-library";
import { type PortfolioDrawdownStatus } from "../../trade-engine";
import {
  consumeTaskDraft,
  type TaskComposerDraftSeed,
  type PaperReview,
  type HubSignalPreview,
  type GoalDomain,
  type TaskEdge,
  type TaskLibraries,
  type TaskRevision,
  type UniversalTask,
} from "../../tasks";
import { useUI } from "../../ui-preferences";
import { type EVMWallet } from "../../evm-wallets";
import {
  type SolanaWallet,
  type VenueAccountPublic,
  type WalletCluster,
  type WalletSecurityPosture,
} from "../../wallets";
import { useWorkspace } from "../../workspace";
import { type ComposerMode } from "../TaskComposerModal";

type TasksTab = "tasks" | "triggers" | "alerts" | "workflows";

function hasPendingTriggerDraft(): boolean {
  try {
    return Boolean(
      typeof sessionStorage !== "undefined" &&
      sessionStorage.getItem(TRIGGER_DRAFT_KEY),
    );
  } catch {
    return false;
  }
}

export function useTaskSession() {
  const { t } = useUI();
  const {
    core,
    streamClient,
    navigate,
    openSettingsModal,
    pushNotification,
    setNoticesOpen,
    agents,
    launchChatPrompt,
  } = useWorkspace();

  const reqCore = useMemo(
    () => ({
      mode: core.mode,
      instanceId: core.instanceId,
      request: core.request,
      stream: core.stream,
    }),
    [core.mode, core.instanceId, core.request, core.stream],
  );

  const [activeTab, setActiveTab] = useState<TasksTab>(() =>
    hasPendingTriggerDraft() ? "triggers" : "tasks",
  );
  const [review, setReview] = useState<{
    task: UniversalTask;
    result?: PaperReview;
    preview?: HubSignalPreview;
    error?: string;
  } | null>(null);
  const [tasks, setTasks] = useState<UniversalTask[]>([]);
  const [edges, setEdges] = useState<TaskEdge[]>([]);
  const [libraries, setLibraries] = useState<TaskLibraries | null>(null);
  const [hubPackages, setHubPackages] = useState<HubPackage[]>([]);
  const [busyHubId, setBusyHubId] = useState("");
  const [syncingHub, setSyncingHub] = useState(false);
  const setNotice = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "tasks",
        tone: "success",
        styleOverride: "toast",
        title: clean,
        dedupeKey: `tasks-notice:${clean}`,
        durationMs: 3800,
      });
    },
    [pushNotification],
  );
  const [wallets, setWallets] = useState<SolanaWallet[]>([]);
  const [clusters, setClusters] = useState<WalletCluster[]>([]);
  const [evmWallets, setEvmWallets] = useState<EVMWallet[]>([]);
  const [venueAccounts, setVenueAccounts] = useState<VenueAccountPublic[]>([]);
  const [securityPosture, setSecurityPosture] =
    useState<WalletSecurityPosture | null>(null);
  const [selectedId, setSelectedId] = useState("");
  const [automationState, setAutomationStateLocal] =
    useState<AutomationControlState | null>(null);
  const [unreadAlerts, setUnreadAlerts] = useState(0);
  const [chatDrafts, setChatDrafts] = useState<ParsedTaskDraft[]>([]);

  const [goalFilter, setGoalFilter] = useState<"" | GoalDomain>("");
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");

  const [composerState, setComposerState] = useState<{
    mode: ComposerMode;
    editTask?: UniversalTask | null;
    draft?: TaskComposerDraftSeed | null;
    draftMemoryId?: string;
  } | null>(null);
  const [libraryOpen, setLibraryOpen] = useState(false);
  const [triggerCreateOpen, setTriggerCreateOpen] = useState(false);
  const [killConfirmOpen, setKillConfirmOpen] = useState(false);
  const [drawdownStatus, setDrawdownStatus] =
    useState<PortfolioDrawdownStatus | null>(null);
  const [resettingDd, setResettingDd] = useState(false);

  const [runningIds, setRunningIds] = useState<string[]>([]);
  const [busyId, setBusyId] = useState("");
  const [reflectBusyId, setReflectBusyId] = useState("");
  const [busyTemplateId, setBusyTemplateId] = useState("");
  const setError = useCallback(
    (msg: string) => {
      const clean = msg.trim();
      if (!clean) return;
      pushNotification({
        source: "tasks",
        tone: "error",
        styleOverride: "toast",
        sound: "error",
        title: clean,
        dedupeKey: `tasks-err:${clean}`,
        durationMs: 5500,
      });
    },
    [pushNotification],
  );

  const [stepUpTarget, setStepUpTarget] = useState<
    | { kind: "activate" | "preapprove"; task: UniversalTask }
    | { kind: "approve_revision"; task: UniversalTask; revision: TaskRevision }
    | null
  >(null);
  const [stepUpPassword, setStepUpPassword] = useState("");
  const [stepUpError, setStepUpError] = useState("");
  const [stepUpBusy, setStepUpBusy] = useState(false);

  // Debounce search input by 250ms to prevent rapid query bursts.
  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedSearch(searchInput.trim());
    }, 250);
    return () => window.clearTimeout(timer);
  }, [searchInput]);

  // Consume navigation drafts on mount and subsequent hash changes.
  useEffect(() => {
    const consumeDraftHandoffs = () => {
      if (hasPendingTriggerDraft()) {
        setActiveTab("triggers");
      }
      const draft = consumeTaskDraft();
      if (draft) {
        setActiveTab("tasks");
        setComposerState({ mode: "single", draft });
      }
    };
    consumeDraftHandoffs();
    window.addEventListener("hashchange", consumeDraftHandoffs);
    return () => {
      window.removeEventListener("hashchange", consumeDraftHandoffs);
    };
  }, []);

  const mountedRef = useRef(true);
  const tasksReqRef = useRef(0);
  const autoMetaReqRef = useRef(0);
  const draftsReqRef = useRef(0);
  const edgesReqRef = useRef(0);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  return {
    t,
    streamClient,
    navigate,
    openSettingsModal,
    setNoticesOpen,
    agents,
    launchChatPrompt,
    reqCore,
    activeTab,
    setActiveTab,
    review,
    setReview,
    tasks,
    setTasks,
    edges,
    setEdges,
    libraries,
    setLibraries,
    hubPackages,
    setHubPackages,
    busyHubId,
    setBusyHubId,
    syncingHub,
    setSyncingHub,
    setNotice,
    wallets,
    setWallets,
    clusters,
    setClusters,
    evmWallets,
    setEvmWallets,
    venueAccounts,
    setVenueAccounts,
    securityPosture,
    setSecurityPosture,
    selectedId,
    setSelectedId,
    automationState,
    setAutomationStateLocal,
    unreadAlerts,
    setUnreadAlerts,
    chatDrafts,
    setChatDrafts,
    goalFilter,
    setGoalFilter,
    searchInput,
    setSearchInput,
    debouncedSearch,
    composerState,
    setComposerState,
    libraryOpen,
    setLibraryOpen,
    triggerCreateOpen,
    setTriggerCreateOpen,
    killConfirmOpen,
    setKillConfirmOpen,
    drawdownStatus,
    setDrawdownStatus,
    resettingDd,
    setResettingDd,
    runningIds,
    setRunningIds,
    busyId,
    setBusyId,
    reflectBusyId,
    setReflectBusyId,
    busyTemplateId,
    setBusyTemplateId,
    setError,
    stepUpTarget,
    setStepUpTarget,
    stepUpPassword,
    setStepUpPassword,
    stepUpError,
    setStepUpError,
    stepUpBusy,
    setStepUpBusy,
    mountedRef,
    tasksReqRef,
    autoMetaReqRef,
    draftsReqRef,
    edgesReqRef,
  };
}
export type TaskSession = ReturnType<typeof useTaskSession>;
