import { useWorkspaceLayout } from "../../use-workspace-layout";
import { useCallback, useEffect, useMemo, useState } from "react";
import { type TradeWorkspaceConfig } from "../../market-data";
import {
  getActiveWorkspace,
  loadTradeWorkspaceStore,
  resolvePopoutFromHash,
  resolveWorkspaceFromHash,
  saveTradeWorkspaceStore,
  selectTradeWorkspace,
  TRADE_WORKSPACES_STORAGE_KEY,
  updateActiveWorkspaceConfig,
  type TradeWorkspaceStore,
} from "../../trade-workspaces";
function loadTradeLayout() {
  try {
    const hash = window.location.hash;
    return loadTradeWorkspaceStore(
      window.localStorage,
      resolvePopoutFromHash(hash).popout ? "" : hash,
    );
  } catch {
    return loadTradeWorkspaceStore(null);
  }
}
function keepActive(
  current: TradeWorkspaceStore,
  incoming: TradeWorkspaceStore,
) {
  return incoming.workspaces.some((w) => w.id === current.activeWorkspaceId)
    ? { ...incoming, activeWorkspaceId: current.activeWorkspaceId }
    : incoming;
}
export function useTradeLayout() {
  const [wsStore, setWsStore] = useWorkspaceLayout(
    TRADE_WORKSPACES_STORAGE_KEY,
    loadTradeLayout,
    saveTradeWorkspaceStore,
    keepActive,
  );
  const [hashState, setHashState] = useState(() =>
    typeof window !== "undefined" ? window.location.hash : "",
  );
  const { popout: popoutPane, tileId: popoutTileId } = useMemo(
    () => resolvePopoutFromHash(hashState),
    [hashState],
  );

  // A pop-out edits its target without making it the main window's default.
  const popoutWorkspace = popoutPane
    ? resolveWorkspaceFromHash(hashState)
    : null;
  const activeWorkspace = getActiveWorkspace(
    popoutWorkspace ? selectTradeWorkspace(wsStore, popoutWorkspace) : wsStore,
  );

  const config = activeWorkspace.config;
  const setConfig = useCallback(
    (
      updater:
        | TradeWorkspaceConfig
        | ((prev: TradeWorkspaceConfig) => TradeWorkspaceConfig),
    ) => {
      setWsStore((prev) => {
        const target = popoutWorkspace
          ? selectTradeWorkspace(prev, popoutWorkspace)
          : prev;
        const currentCfg = getActiveWorkspace(target).config;
        const nextCfg =
          typeof updater === "function" ? updater(currentCfg) : updater;
        if (nextCfg === currentCfg) return prev;
        const next = updateActiveWorkspaceConfig(target, nextCfg);
        return target === prev
          ? next
          : { ...next, activeWorkspaceId: prev.activeWorkspaceId };
      });
    },
    [popoutWorkspace],
  );

  useEffect(() => {
    if (typeof window === "undefined") return;
    const onHash = () => {
      setHashState(window.location.hash);
      const wsId = resolveWorkspaceFromHash(window.location.hash);
      if (wsId && !resolvePopoutFromHash(window.location.hash).popout) {
        setWsStore((prev) => selectTradeWorkspace(prev, wsId));
      }
    };
    window.addEventListener("hashchange", onHash);
    return () => {
      window.removeEventListener("hashchange", onHash);
    };
  }, []);

  return {
    wsStore,
    setWsStore,
    activeWorkspace,
    config,
    setConfig,
    popoutPane,
    popoutTileId,
  };
}
export type TradeLayout = ReturnType<typeof useTradeLayout>;
