import { useEffect, useRef, useState } from "react";
import { useUI } from "../../ui-preferences";
import {
  Check,
  ChevronDown,
  ChevronRight,
  Copy,
  Download,
  ExternalLink,
  Layers,
  LayoutGrid,
  Pencil,
  Plus,
  Trash2,
  Upload,
  X,
} from "../../icons";
import type {
  FreeformPaneId,
  TradeLayoutMode,
  TradeLinkGroup,
  TradeTerminalTemplateId,
} from "../../market-data";
import {
  TRADE_GRID_LAYOUTS,
  TRADE_PANE_CATALOG,
  TRADE_TERMINAL_TEMPLATES,
} from "./trade-terminal-templates";
import {
  buildWorkspaceHash,
  exportWorkspaceStoreJson,
  getActiveWorkspace,
  workspaceLabelSummary,
  type TradeWorkspaceStore,
} from "../../trade-workspaces";

type InlinePanel = "none" | "rename" | "saveTemplate" | "manageTemplates";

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
  terminalTemplate = "compact",
  syncCrosshair,
  syncSymbol,
  syncInterval,
  linkGroup,
  onSetLayout,
  onSetLayoutPreset,
  onSetFreeform,
  onSelectTerminalTemplate,
  onResetFreeform,
  onFocusFreeformPane,
  onToggleCrosshair,
  onToggleSyncSymbol,
  onToggleSyncInterval,
  onSetLinkGroup,
  onSelect,
  onCreate,
  onDuplicate,
  onRename,
  onDelete,
  onToggleCompactTabs,
  onSaveTemplate,
  onApplyTemplate,
  onDeleteTemplate,
  onImportBackup,
}: {
  store: TradeWorkspaceStore;
  layout: TradeLayoutMode;
  layoutPreset: "default" | "flipped" | "pro";
  freeform?: boolean;
  terminalTemplate?: TradeTerminalTemplateId;
  syncCrosshair: boolean;
  syncSymbol: boolean;
  syncInterval: boolean;
  linkGroup: TradeLinkGroup;
  onSetLayout: (layout: TradeLayoutMode) => void;
  onSetLayoutPreset: (preset: "default" | "flipped" | "pro") => void;
  onSetFreeform?: (enabled: boolean) => void;
  onSelectTerminalTemplate?: (tpl: TradeTerminalTemplateId) => void;
  onResetFreeform?: () => void;
  onFocusFreeformPane?: (paneId: FreeformPaneId) => void;
  onToggleCrosshair: () => void;
  onToggleSyncSymbol: () => void;
  onToggleSyncInterval: () => void;
  onSetLinkGroup: (group: TradeLinkGroup) => void;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onDuplicate: () => void;
  onRename: (id: string, nextName: string) => void;
  onDelete: (id: string) => void;
  onToggleCompactTabs: () => void;
  onSaveTemplate: (name: string) => void;
  onApplyTemplate: (templateId: string) => void;
  onDeleteTemplate: (templateId: string) => void;
  onImportBackup: (raw: string) => { ok: true } | { ok: false; error: string };
}) {
  const { t } = useUI();
  const [open, setOpen] = useState(false);
  const [openListExpanded, setOpenListExpanded] = useState(false);
  const [inlinePanel, setInlinePanel] = useState<InlinePanel>("none");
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
        <LayoutGrid size={14} aria-hidden="true" />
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
          <div className="trd-ws-section-label">{t("Open")}</div>
          <button
            type="button"
            className="trd-ws-open-toggle"
            data-testid="trade-ws-open-list-toggle"
            onClick={() => setOpenListExpanded((v) => !v)}
          >
            <strong className="trd-ws-active-title">{active.name}</strong>
            <span className="trd-ws-sym-hint">
              {workspaceLabelSummary(active.config)}
            </span>
            {openListExpanded ? (
              <ChevronDown size={13} aria-hidden="true" />
            ) : (
              <ChevronRight size={13} aria-hidden="true" />
            )}
          </button>

          {openListExpanded && (
            <div className="trd-ws-saved-list" data-testid="trade-ws-list">
              {store.workspaces.map((ws) => {
                const isActive = ws.id === active.id;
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
                        setOpenListExpanded(false);
                        setOpen(false);
                      }}
                    >
                      <span>{ws.name}</span>
                      <span className="trd-ws-sym-hint">
                        {workspaceLabelSummary(ws.config)}
                      </span>
                    </button>
                    <button
                      type="button"
                      className="trd-ws-mini-icon"
                      title={t("Open in new tab")}
                      aria-label={`${t("Open in new tab")} ${ws.name}`}
                      onClick={() => openInNewTab(ws.id)}
                    >
                      <ExternalLink size={12} aria-hidden="true" />
                    </button>
                    {store.workspaces.length > 1 && (
                      <button
                        type="button"
                        className="trd-ws-mini-icon"
                        title={t("Delete workspace")}
                        aria-label={`${t("Delete workspace")} ${ws.name}`}
                        onClick={() => onDelete(ws.id)}
                      >
                        <Trash2 size={12} aria-hidden="true" />
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          <div className="trd-ws-divider" />

          <div className="trd-ws-section-label">{t("Grid layout")}</div>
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

            <div className="trd-ws-subrow-label">{t("Templates")}</div>
            <div
              className="trd-ws-freeform-pills"
              role="group"
              aria-label={t("Templates")}
            >
              {TRADE_TERMINAL_TEMPLATES.map((tpl) => {
                const isActiveTpl =
                  (tpl.modular && freeform && terminalTemplate === tpl.id) ||
                  (!tpl.modular && !freeform);
                return (
                  <button
                    key={tpl.id}
                    type="button"
                    data-testid={
                      tpl.id === "scalper"
                        ? "trade-preset-freeform"
                        : `trade-ws-template-${tpl.id}`
                    }
                    className={`trade-mini-btn ${isActiveTpl ? "is-selected" : ""}`}
                    aria-pressed={isActiveTpl}
                    onClick={() => {
                      if (onSelectTerminalTemplate) {
                        onSelectTerminalTemplate(tpl.id);
                      } else if (tpl.modular) {
                        onSetFreeform?.(true);
                      } else {
                        onSetFreeform?.(false);
                      }
                    }}
                  >
                    {t(tpl.labelKey)}
                  </button>
                );
              })}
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

            {freeform && (
              <div
                className="trd-ws-freeform-bar"
                data-testid="trade-freeform-controls"
              >
                <div className="trd-ws-freeform-head">
                  <span className="trd-ws-subrow-label">{t("Panes")}</span>
                  {onResetFreeform && (
                    <button
                      type="button"
                      className="trade-mini-btn"
                      data-testid="trade-freeform-reset"
                      onClick={() => {
                        onResetFreeform();
                        setOpen(false);
                      }}
                    >
                      {t("Reset layout")}
                    </button>
                  )}
                </div>
                {onFocusFreeformPane && (
                  <div className="trd-ws-freeform-pills">
                    {TRADE_PANE_CATALOG.map((pane) => (
                      <button
                        key={pane.id}
                        type="button"
                        className="trade-mini-btn"
                        data-testid={`trade-freeform-pane-${pane.id}`}
                        onClick={() => onFocusFreeformPane(pane.id)}
                      >
                        {t(pane.labelKey)}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}

            <div
              className="trd-ws-sync-row"
              role="group"
              aria-label={t("Sync crosshairs")}
            >
              <button
                type="button"
                className={`trade-mini-btn ${syncCrosshair ? "is-selected" : ""}`}
                aria-label={t("Sync crosshairs")}
                aria-pressed={syncCrosshair}
                onClick={onToggleCrosshair}
              >
                {t("Sync crosshairs")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn ${syncSymbol ? "is-selected" : ""}`}
                aria-label={t("Sync symbol")}
                aria-pressed={syncSymbol}
                onClick={onToggleSyncSymbol}
              >
                {t("Sym")}
              </button>
              <button
                type="button"
                className={`trade-mini-btn ${syncInterval ? "is-selected" : ""}`}
                aria-label={t("Sync interval")}
                aria-pressed={syncInterval}
                onClick={onToggleSyncInterval}
              >
                {t("TF")}
              </button>
            </div>

            <div className="trd-ws-subrow-label">{t("Link group")}</div>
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
              className="trd-ws-item"
              data-testid="trade-ws-new"
              onClick={() => {
                onCreate();
                setOpen(false);
              }}
            >
              <Plus size={14} aria-hidden="true" />
              <span>{t("New workspace")}</span>
            </button>

            <button
              type="button"
              className="trd-ws-item"
              data-testid="trade-ws-duplicate"
              onClick={() => {
                onDuplicate();
                setOpen(false);
              }}
            >
              <Copy size={14} aria-hidden="true" />
              <span>{t("Duplicate current workspace")}</span>
            </button>

            <button
              type="button"
              className="trd-ws-item"
              data-testid="trade-ws-open-new-tab"
              onClick={() => {
                openInNewTab(active.id);
                setOpen(false);
              }}
            >
              <ExternalLink size={14} aria-hidden="true" />
              <span>{t("Open in new tab")}</span>
            </button>

            <button
              type="button"
              className="trd-ws-item"
              data-testid="trade-ws-rename"
              onClick={() => {
                setDraftName(active.name);
                setInlinePanel((p) => (p === "rename" ? "none" : "rename"));
              }}
            >
              <Pencil size={14} aria-hidden="true" />
              <span>{t("Rename current workspace")}</span>
            </button>

            {inlinePanel === "rename" && (
              <form
                className="trd-ws-inline-form"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (draftName.trim()) {
                    onRename(active.id, draftName);
                  }
                  setInlinePanel("none");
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
            )}

            <button
              type="button"
              className="trd-ws-item"
              data-testid="trade-ws-save-template"
              onClick={() => {
                setDraftName(`${active.name} Template`);
                setInlinePanel((p) =>
                  p === "saveTemplate" ? "none" : "saveTemplate",
                );
              }}
            >
              <Layers size={14} aria-hidden="true" />
              <span>{t("Save as template...")}</span>
            </button>

            {inlinePanel === "saveTemplate" && (
              <form
                className="trd-ws-inline-form"
                onSubmit={(e) => {
                  e.preventDefault();
                  if (draftName.trim()) {
                    onSaveTemplate(draftName);
                  }
                  setInlinePanel("none");
                }}
              >
                <input
                  value={draftName}
                  onChange={(e) => setDraftName(e.target.value)}
                  maxLength={48}
                  autoFocus
                  aria-label={t("Save as template...")}
                />
                <button type="submit" className="wt-btn-ghost">
                  <Check size={12} aria-hidden="true" />
                </button>
              </form>
            )}

            <button
              type="button"
              className="trd-ws-item"
              data-testid="trade-ws-manage-templates"
              onClick={() =>
                setInlinePanel((p) =>
                  p === "manageTemplates" ? "none" : "manageTemplates",
                )
              }
            >
              <Layers size={14} aria-hidden="true" />
              <span>{t("Manage templates...")}</span>
              {store.templates.length > 0 && (
                <span className="trd-ws-sym-hint">
                  {store.templates.length}
                </span>
              )}
            </button>

            {inlinePanel === "manageTemplates" && (
              <div className="trd-ws-saved-list">
                {store.templates.length === 0 ? (
                  <div className="trd-ws-empty">{t("No saved templates")}</div>
                ) : (
                  store.templates.map((tpl) => (
                    <div key={tpl.id} className="trd-ws-saved-row">
                      <button
                        type="button"
                        className="trd-ws-saved-pick"
                        onClick={() => {
                          onApplyTemplate(tpl.id);
                          setInlinePanel("none");
                          setOpen(false);
                        }}
                      >
                        <span>{tpl.name}</span>
                        <span className="trd-ws-sym-hint">
                          {workspaceLabelSummary(tpl.config)}
                        </span>
                      </button>
                      <button
                        type="button"
                        className="trd-ws-mini-icon"
                        aria-label={`${t("Delete")} ${tpl.name}`}
                        onClick={() => onDeleteTemplate(tpl.id)}
                      >
                        <Trash2 size={12} aria-hidden="true" />
                      </button>
                    </div>
                  ))
                )}
              </div>
            )}

            <button
              type="button"
              className="trd-ws-item is-toggle"
              data-testid="trade-ws-compact-tabs"
              onClick={onToggleCompactTabs}
            >
              <span className="trd-ws-item-bold">{t("Compact tabs")}</span>
              {store.compactTabs ? (
                <Check size={13} aria-hidden="true" />
              ) : (
                <ChevronRight size={13} aria-hidden="true" />
              )}
            </button>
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
  onDelete,
}: {
  store: TradeWorkspaceStore;
  onSelect: (id: string) => void;
  onCreate: () => void;
  onDuplicate: (id: string) => void;
  onDelete: (id: string) => void;
}) {
  const { t } = useUI();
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
              onClick={() => onSelect(ws.id)}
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
    </div>
  );
}
