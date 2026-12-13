import { useEffect, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import {
  Check,
  ChevronUp,
  Copy,
  Download,
  ExternalLink,
  Pencil,
  Plus,
  RotateCcw,
  SlidersHorizontal,
  Trash2,
  Upload,
  X,
} from "../../icons";
import type { TradeLayoutMode, TradeLinkGroup } from "../../market-data";
import { TRADE_GRID_LAYOUTS } from "./trade-terminal-templates";
import {
  buildWorkspaceHash,
  exportWorkspaceStoreJson,
  getActiveWorkspace,
  workspaceLabelSummary,
  type TradeWorkspaceStore,
} from "../../trade-workspaces";

type InlinePanel = "none" | "rename";

const GRID_LAYOUTS = TRADE_GRID_LAYOUTS;

const LINK_GROUPS: { id: TradeLinkGroup; label: string }[] = [
  { id: "none", label: "None" },
  { id: "red", label: "Red" },
  { id: "blue", label: "Blue" },
  { id: "green", label: "Green" },
];

const PANE_PRESETS: { id: "default" | "flipped" | "pro"; label: string }[] = [
  { id: "default", label: "Default" },
  { id: "flipped", label: "Flipped" },
  { id: "pro", label: "Pro" },
];

export function TradeWorkspaceMenu({
  store,
  layout,
  layoutPreset,
  freeform = false,
  syncCrosshair,
  syncSymbol,
  syncInterval,
  linkGroup,
  onSetLayout,
  onSetLayoutPreset,
  onToggleCrosshair,
  onToggleSyncSymbol,
  onToggleSyncInterval,
  onSetLinkGroup,
  onSelect,
  onCreate,
  onDuplicate,
  onRename,
  onDelete,
  onResetWorkspace,
  onResetAllWorkspaces,
  onToggleCompactTabs,
  onImportBackup,
}: {
  store: TradeWorkspaceStore;
  layout: TradeLayoutMode;
  layoutPreset: "default" | "flipped" | "pro";
  freeform?: boolean;
  syncCrosshair: boolean;
  syncSymbol: boolean;
  syncInterval: boolean;
  linkGroup: TradeLinkGroup;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onSetLayoutPreset: (preset: "default" | "flipped" | "pro") => void;
  onToggleCrosshair: () => void;
  onToggleSyncSymbol: () => void;
  onToggleSyncInterval: () => void;
  onSetLinkGroup: (group: TradeLinkGroup) => void;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onDuplicate: () => void;
  onRename: (id: string, nextName: string) => void;
  onDelete: (id: string) => void;
  onResetWorkspace?: () => void;
  onResetAllWorkspaces?: () => void;
  onToggleCompactTabs: () => void;
  onImportBackup: (raw: string) => { ok: true } | { ok: false; error: string };
}) {
  const { t } = useUI();
  const [open, setOpen] = useState(false);
  const [inlinePanel, setInlinePanel] = useState<InlinePanel>("none");
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [draftName, setDraftName] = useState("");
  const [importError, setImportError] = useState("");
  const rootRef = useRef<HTMLDivElement | null>(null);
  const fileRef = useRef<HTMLInputElement | null>(null);

  const active = getActiveWorkspace(store);

  useEffect(() => {
    if (!open) return;
    function onPointerDown(e: MouseEvent) {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
        setInlinePanel("none");
        setImportError("");
      }
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") {
        setOpen(false);
        setInlinePanel("none");
        setImportError("");
      }
    }
    window.addEventListener("mousedown", onPointerDown);
    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("mousedown", onPointerDown);
      window.removeEventListener("keydown", onKeyDown);
    };
  }, [open]);

  function openInNewTab(id: string) {
    if (typeof window === "undefined") return;
    const url = `${window.location.pathname}${window.location.search}${buildWorkspaceHash(id)}`;
    window.open(url, "_blank", "noopener");
  }

  function handleExport() {
    const json = exportWorkspaceStoreJson(store);
    const blob = new Blob([json], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "fased-trade-workspaces.json";
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
    setOpen(false);
  }

  function handleFileChange(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file) return;
    if (file.size > 256 * 1024) {
      setImportError("Workspace backup file exceeds 256 KiB limit");
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      const text = typeof reader.result === "string" ? reader.result : "";
      const res = onImportBackup(text);
      if (!res.ok) {
        setImportError(res.error);
      } else {
        setImportError("");
        setOpen(false);
      }
    };
    reader.readAsText(file);
  }

  return (
    <div className="trd-ws-anchor" ref={rootRef}>
      <button
        type="button"
        className={`f-icon-btn trd-ws-trigger ${open ? "is-open is-selected" : ""}`}
        data-testid="trade-ws-trigger"
        data-workspace-name={active.name}
        data-link-group={linkGroup}
        aria-label={`${t("Workspace")}: ${active.name}`}
        title={`${t("Workspace")}: ${active.name}`}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => {
          setOpen((v) => !v);
          setInlinePanel("none");
          setImportError("");
        }}
      >
        <SlidersHorizontal size={14} aria-hidden="true" />
        {linkGroup !== "none" && (
          <span className={`trd-link-dot is-${linkGroup}`} aria-hidden="true" />
        )}
      </button>

      <input
        ref={fileRef}
        type="file"
        accept="application/json,.json"
        className="trd-ws-hidden-file"
        onChange={handleFileChange}
      />

      {open && (
        <div
          className="trd-ws-popover"
          data-testid="trade-ws-popover"
          role="menu"
          aria-label={t("Workspaces")}
        >
          <div className="trd-ws-head-row">
            <span className="trd-ws-section-label">{t("Workspaces")}</span>
            <div className="trd-ws-head-acts">
              <button
                type="button"
                className="trd-ws-mini-chip"
                data-testid="trade-ws-new"
                title={t("New workspace")}
                onClick={() => {
                  onCreate();
                  setOpen(false);
                }}
              >
                <Plus size={11} aria-hidden="true" />
                <span>{t("New")}</span>
              </button>
              <button
                type="button"
                className="trd-ws-mini-icon"
                data-testid="trade-ws-duplicate"
                title={t("Duplicate current workspace")}
                aria-label={t("Duplicate current workspace")}
                onClick={() => {
                  onDuplicate();
                  setOpen(false);
                }}
              >
                <Copy size={12} aria-hidden="true" />
              </button>
            </div>
          </div>

          <div className="trd-ws-saved-list" data-testid="trade-ws-list">
            {store.workspaces.map((ws) => {
              const isActive = ws.id === active.id;
              const isEditing =
                inlinePanel === "rename" && renamingId === ws.id;
              if (isEditing) {
                return (
                  <form
                    key={ws.id}
                    className="trd-ws-inline-form"
                    onSubmit={(e) => {
                      e.preventDefault();
                      if (draftName.trim()) {
                        onRename(ws.id, draftName);
                      }
                      setInlinePanel("none");
                      setRenamingId(null);
                    }}
                  >
                    <input
                      value={draftName}
                      onChange={(e) => setDraftName(e.target.value)}
                      maxLength={48}
                      autoFocus
                      aria-label={t("Rename current workspace")}
                    />
                    <button type="submit" className="wt-btn-ghost">
                      <Check size={12} aria-hidden="true" />
                    </button>
                  </form>
                );
              }
              return (
                <div
                  key={ws.id}
                  className={`trd-ws-saved-row ${isActive ? "is-active" : ""}`}
                >
                  <button
                    type="button"
                    className="trd-ws-saved-pick"
                    onClick={() => {
                      onSelect(ws.id);
                      setOpen(false);
                    }}
                  >
                    <span className="trd-ws-saved-name">
                      {isActive && <Check size={11} aria-hidden="true" />}
                      <span>{ws.name}</span>
                    </span>
                    <span className="trd-ws-sym-hint">
                      {workspaceLabelSummary(ws.config)}
                    </span>
                  </button>
                  <button
                    type="button"
                    className="trd-ws-mini-icon"
                    data-testid={isActive ? "trade-ws-rename" : undefined}
                    title={t("Rename")}
                    aria-label={`${t("Rename")} ${ws.name}`}
                    onClick={() => {
                      setDraftName(ws.name);
                      setRenamingId(ws.id);
                      setInlinePanel("rename");
                    }}
                  >
                    <Pencil size={11} aria-hidden="true" />
                  </button>
                  <button
                    type="button"
                    className="trd-ws-mini-icon"
                    data-testid={isActive ? "trade-ws-open-new-tab" : undefined}
                    title={t("Open in new tab")}
                    aria-label={`${t("Open in new tab")} ${ws.name}`}
                    onClick={() => openInNewTab(ws.id)}
                  >
                    <ExternalLink size={11} aria-hidden="true" />
                  </button>
                  {store.workspaces.length > 1 && (
                    <button
                      type="button"
                      className="trd-ws-mini-icon"
                      title={t("Delete workspace")}
                      aria-label={`${t("Delete workspace")} ${ws.name}`}
                      onClick={() => onDelete(ws.id)}
                    >
                      <Trash2 size={11} aria-hidden="true" />
                    </button>
                  )}
                </div>
              );
            })}
          </div>

          <div className="trd-ws-divider" />

          <div className="trd-ws-section-label">{t("Grid")}</div>
          <div className="trd-ws-controls-block">
            <div
              className="trd-layout-seg trd-ws-seg-full trd-ws-grid-7"
              role="group"
              aria-label={t("Grid layout")}
            >
              {GRID_LAYOUTS.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  data-testid={`trade-grid-layout-${item.id}`}
                  className={layout === item.id ? "is-selected" : ""}
                  aria-pressed={layout === item.id}
                  onClick={() => onSetLayout(item.id)}
                >
                  {item.label}
                </button>
              ))}
            </div>

            {!freeform && (
              <>
                <div className="trd-ws-subrow-label">{t("Dock")}</div>
                <div
                  className="trd-layout-seg trd-ws-seg-full"
                  role="group"
                  aria-label={t("Dock")}
                >
                  {PANE_PRESETS.map((preset) => {
                    const activePreset = layoutPreset === preset.id;
                    return (
                      <button
                        key={preset.id}
                        type="button"
                        className={activePreset ? "is-selected" : ""}
                        aria-pressed={activePreset}
                        onClick={() => onSetLayoutPreset(preset.id)}
                      >
                        {t(preset.label)}
                      </button>
                    );
                  })}
                </div>
              </>
            )}

            <div className="trd-ws-subrow-label">{t("Sync")}</div>
            <div
              className="trd-ws-sync-row"
              role="group"
              aria-label={t("Sync")}
            >
              <button
                type="button"
                className={`trade-mini-btn ${syncCrosshair ? "is-selected" : ""}`}
                aria-label={t("Sync crosshairs")}
                title={t(
                  "Mirror crosshair time across all charts in a multi-chart grid",
                )}
                aria-pressed={syncCrosshair}
                onClick={onToggleCrosshair}
              >
                {t("Crosshair")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn ${syncSymbol ? "is-selected" : ""}`}
                aria-label={t("Sync symbol")}
                title={t(
                  "Keep all charts in a multi-chart grid on the same ticker",
                )}
                aria-pressed={syncSymbol}
                onClick={onToggleSyncSymbol}
              >
                {t("Symbol")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn ${syncInterval ? "is-selected" : ""}`}
                aria-label={t("Sync interval")}
                title={t(
                  "Keep all charts in a multi-chart grid on the same timeframe",
                )}
                aria-pressed={syncInterval}
                onClick={onToggleSyncInterval}
              >
                {t("Timeframe")}
              </button>
            </div>

            <div
              className="trd-ws-subrow-label"
              title={t(
                "Sync symbol and timeframe across browser tabs in the same color group (via Open in new tab)",
              )}
            >
              {t("Link")}
            </div>
            <div
              className="trd-link-group-row"
              role="group"
              aria-label={t("Link group")}
              data-testid="trade-link-group-row"
            >
              {LINK_GROUPS.map((lg) => (
                <button
                  key={lg.id}
                  type="button"
                  className={`trade-mini-btn ${linkGroup === lg.id ? "is-selected" : ""}`}
                  data-testid={`trade-link-group-${lg.id}`}
                  title={
                    lg.id === "none"
                      ? t("Keep this tab independent from other browser tabs")
                      : t(
                          "Sync symbol and timeframe across browser tabs in the same color group (via Open in new tab)",
                        )
                  }
                  aria-pressed={linkGroup === lg.id}
                  onClick={() => onSetLinkGroup(lg.id)}
                >
                  <span
                    className={`trd-link-dot is-${lg.id}`}
                    aria-hidden="true"
                  />
                  <span>{t(lg.label)}</span>
                </button>
              ))}
            </div>
          </div>

          <div className="trd-ws-divider" />

          <div className="trd-ws-actions">
            <button
              type="button"
              className="trd-ws-item is-toggle"
              data-testid="trade-ws-compact-tabs"
              onClick={onToggleCompactTabs}
            >
              <span className="trd-ws-item-bold">
                {t("Show workspace bar")}
              </span>
              {store.compactTabs ? (
                <Check size={13} aria-hidden="true" />
              ) : null}
            </button>

            {onResetWorkspace && (
              <button
                type="button"
                className="trd-ws-item"
                data-testid="trade-ws-reset"
                title={t(
                  "Restore this workspace to its default layout, panes, and settings",
                )}
                onClick={() => {
                  onResetWorkspace();
                  setOpen(false);
                }}
              >
                <RotateCcw size={14} aria-hidden="true" />
                <span>{t("Reset layout")}</span>
              </button>
            )}

            {onResetAllWorkspaces && (
              <button
                type="button"
                className="trd-ws-item"
                data-testid="trade-ws-reset-all"
                title={t("Reset back to a single clean Workspace 1")}
                onClick={() => {
                  onResetAllWorkspaces();
                  setOpen(false);
                }}
              >
                <Trash2 size={14} aria-hidden="true" />
                <span>{t("Reset all")}</span>
              </button>
            )}
          </div>

          <div className="trd-ws-divider" />

          <div className="trd-ws-actions">
            <button
              type="button"
              className="trd-ws-item"
              data-testid="trade-ws-export"
              onClick={handleExport}
            >
              <Download size={14} aria-hidden="true" />
              <span>{t("Export backup")}</span>
            </button>

            <button
              type="button"
              className="trd-ws-item"
              data-testid="trade-ws-import"
              onClick={() => fileRef.current?.click()}
            >
              <Upload size={14} aria-hidden="true" />
              <span>{t("Import backup")}</span>
            </button>
          </div>

          {importError && (
            <p className="trd-ws-error" role="alert">
              {importError}
            </p>
          )}
        </div>
      )}
    </div>
  );
}

export function TradeWorkspaceCompactTabs({
  store,
  onSelect,
  onCreate,
  onDuplicate,
  onRename,
  onDelete,
  onHideBar,
}: {
  store: TradeWorkspaceStore;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onDuplicate: (id: string) => void;
  onRename?: (id: string, nextName: string) => void;
  onDelete: (id: string) => void;
  onHideBar?: () => void;
}) {
  const { t } = useUI();
  const [editingId, setEditingId] = useState<string | null>(null);
  const [draft, setDraft] = useState("");
  if (!store.compactTabs) return null;

  return (
    <div
      className="trd-ws-compact-bar"
      data-testid="trade-ws-compact-bar"
      role="tablist"
      aria-label={t("Workspaces")}
    >
      {store.workspaces.map((ws) => {
        const active = ws.id === store.activeWorkspaceId;
        if (editingId === ws.id && onRename) {
          return (
            <form
              key={ws.id}
              className="trd-ws-tab is-active"
              onSubmit={(e) => {
                e.preventDefault();
                if (draft.trim()) onRename(ws.id, draft.trim());
                setEditingId(null);
              }}
            >
              <input
                className="trd-ws-tab-rename-input"
                value={draft}
                maxLength={48}
                autoFocus
                onChange={(e) => setDraft(e.target.value)}
                onBlur={() => {
                  if (draft.trim()) onRename(ws.id, draft.trim());
                  setEditingId(null);
                }}
              />
            </form>
          );
        }
        return (
          <div
            key={ws.id}
            className={`trd-ws-tab ${active ? "is-active" : ""}`}
            data-testid={`trade-ws-tab-${ws.id}`}
          >
            <button
              type="button"
              role="tab"
              aria-selected={active}
              className="trd-ws-tab-pick"
              title={onRename ? t("Double-click to rename") : ws.name}
              onClick={() => onSelect(ws.id)}
              onDoubleClick={() => {
                if (!onRename) return;
                setDraft(ws.name);
                setEditingId(ws.id);
              }}
            >
              <span>{ws.name}</span>
              <span className="trd-ws-sym-hint">
                {workspaceLabelSummary(ws.config)}
              </span>
            </button>
            <button
              type="button"
              className="trd-ws-tab-icon"
              title={t("Duplicate current workspace")}
              aria-label={`${t("Duplicate current workspace")} ${ws.name}`}
              onClick={() => onDuplicate(ws.id)}
            >
              <Copy size={11} aria-hidden="true" />
            </button>
            {store.workspaces.length > 1 && (
              <button
                type="button"
                className="trd-ws-tab-icon"
                title={t("Delete workspace")}
                aria-label={`${t("Delete workspace")} ${ws.name}`}
                onClick={() => onDelete(ws.id)}
              >
                <X size={11} aria-hidden="true" />
              </button>
            )}
          </div>
        );
      })}
      <button
        type="button"
        className="trd-ws-tab-add"
        title={t("New workspace")}
        aria-label={t("New workspace")}
        onClick={onCreate}
      >
        <Plus size={12} aria-hidden="true" />
      </button>
      {onHideBar && (
        <button
          type="button"
          className="trd-ws-tab-hide"
          data-testid="trade-ws-hide-bar"
          title={t("Hide workspace bar")}
          aria-label={t("Hide workspace bar")}
          onClick={onHideBar}
        >
          <ChevronUp size={12} aria-hidden="true" />
        </button>
      )}
    </div>
  );
}
