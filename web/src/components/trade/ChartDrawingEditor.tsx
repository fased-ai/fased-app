import { useEffect, useState } from "react";
import { useUI } from "../../ui-preferences";
import { Pencil, Trash2, X } from "../../icons";
import {
  TRADING_STAMPS,
  formatDrawingKindBadge,
  type TradingStampId,
} from "./drawing-catalog";
import {
  DRAWING_SWATCH_TOKENS,
  getDrawingStyle,
  setDrawingStyle,
} from "./drawing-styles";
import { type ChartDrawing } from "../../market-data";

export function ChartDrawingEditor({
  tileId,
  selectedDrawing,
  onUpdateDrawingFull,
  setActiveStamp,
  handleDeleteSingleDrawing,
  onClose,
  effectiveDrawingsLocked,
}: {
  tileId: string;
  selectedDrawing: ChartDrawing;
  onUpdateDrawingFull?: (d: ChartDrawing) => void;
  setActiveStamp: (stamp: TradingStampId) => void;
  handleDeleteSingleDrawing: (id: string) => void;
  onClose: () => void;
  effectiveDrawingsLocked: boolean;
}) {
  const { t } = useUI();
  const [drawSubMenu, setDrawSubMenu] = useState<"color" | "edit" | null>(null);
  const [drawingStyleRev, setDrawingStyleRev] = useState(0);
  const curStyle = (void drawingStyleRev, getDrawingStyle(selectedDrawing.id));

  const [drawingLabelDraft, setDrawingLabelDraft] = useState(
    selectedDrawing.label ?? "",
  );
  useEffect(
    () => setDrawingLabelDraft(selectedDrawing.label ?? ""),
    [selectedDrawing.label],
  );
  const applyStylePatch = (patch: Parameters<typeof setDrawingStyle>[1]) => {
    setDrawingStyle(selectedDrawing.id, patch);
    setDrawingStyleRev((n) => n + 1);
    onUpdateDrawingFull?.({
      ...selectedDrawing,
      updatedAt: Date.now(),
    });
  };
  return (
    <div
      className="trd-draw-popover"
      data-testid={`chart-selected-drawing-bar-${tileId}`}
    >
      <span className="trd-draw-kind-chip mono">
        {formatDrawingKindBadge(selectedDrawing.kind)}
      </span>
      {selectedDrawing.kind === "stamp" && (
        <div className="trd-draw-stamp-inline">
          <select
            className="trd-draw-stamp-select"
            aria-label={t("Trading Stamp")}
            value={
              typeof selectedDrawing.meta?.stamp === "string"
                ? selectedDrawing.meta.stamp
                : "star"
            }
            onChange={(e) => {
              const nextStamp = e.target.value as TradingStampId;
              setActiveStamp(nextStamp);
              onUpdateDrawingFull?.({
                ...selectedDrawing,
                meta: {
                  ...(selectedDrawing.meta ?? {}),
                  stamp: nextStamp,
                },
                updatedAt: Date.now(),
              });
            }}
          >
            {TRADING_STAMPS.map((st) => (
              <option key={st.id} value={st.id}>
                {t(st.label)}
              </option>
            ))}
          </select>
        </div>
      )}
      <div className="trd-draw-pop-anchor">
        <button
          type="button"
          className={`trd-draw-color-trigger ${drawSubMenu === "color" ? "is-open" : ""}`}
          aria-label={t("Color")}
          title={t("Color")}
          aria-expanded={drawSubMenu === "color"}
          onClick={() =>
            setDrawSubMenu((cur) => (cur === "color" ? null : "color"))
          }
        >
          <span
            className={`trd-draw-dot trd-swatch-${curStyle.color || "cyan"}`}
          />
        </button>
        {drawSubMenu === "color" && (
          <div
            className="trade-tile-popover trd-draw-color-menu"
            role="group"
            aria-label={t("Color")}
          >
            {DRAWING_SWATCH_TOKENS.map((sw) => (
              <button
                key={sw.id}
                type="button"
                className={`trd-draw-swatch trd-swatch-${sw.id} ${curStyle.color === sw.id ? "is-selected" : ""}`}
                title={sw.label}
                aria-label={sw.label}
                aria-pressed={curStyle.color === sw.id}
                onClick={() => {
                  applyStylePatch({ color: sw.id });
                  setDrawSubMenu(null);
                }}
              />
            ))}
          </div>
        )}
      </div>
      <div className="trd-draw-seg" role="group">
        {([1, 2, 3] as const).map((lw) => (
          <button
            key={lw}
            type="button"
            className={`trd-draw-seg-btn ${
              (curStyle.lineWidth ?? 1) === lw ? "is-selected" : ""
            }`}
            onClick={() => applyStylePatch({ lineWidth: lw })}
          >
            {`${lw}px`}
          </button>
        ))}
      </div>
      <button
        type="button"
        className={`trd-draw-seg-btn ${curStyle.lineStyle === "dashed" ? "is-selected" : ""}`}
        onClick={() =>
          applyStylePatch({
            lineStyle: curStyle.lineStyle === "dashed" ? "solid" : "dashed",
          })
        }
      >
        {curStyle.lineStyle === "dashed" ? t("Dashed") : t("Solid")}
      </button>
      <div className="trd-draw-pop-anchor">
        <button
          type="button"
          className={`trd-draw-icon-btn ${drawSubMenu === "edit" ? "is-selected" : ""}`}
          aria-label={t("Edit")}
          title={t("Edit")}
          aria-expanded={drawSubMenu === "edit"}
          onClick={() =>
            setDrawSubMenu((cur) => (cur === "edit" ? null : "edit"))
          }
        >
          <Pencil size={12} aria-hidden="true" />
        </button>
        {drawSubMenu === "edit" && (
          <div className="trade-tile-popover trd-draw-edit-menu">
            {(["p1", "p2", "p3"] as const).map((field) => {
              const point = selectedDrawing[field];
              return (
                point && (
                  <label key={field} className="trd-draw-edit-row">
                    <span className="subtle">{field.toUpperCase()}</span>
                    <input
                      key={point.price}
                      type="number"
                      step="any"
                      className="trd-selected-draw-price mono"
                      data-testid={`chart-drawing-${field}-${tileId}`}
                      defaultValue={point.price}
                      onBlur={(e) => {
                        const price = e.currentTarget.valueAsNumber;
                        if (!Number.isFinite(price) || price <= 0) {
                          e.currentTarget.value = String(point.price);
                          return;
                        }
                        if (price !== point.price)
                          onUpdateDrawingFull?.({
                            ...selectedDrawing,
                            [field]: { ...point, price },
                            updatedAt: Date.now(),
                          });
                      }}
                      onKeyDown={(e) => {
                        if (e.key === "Enter") e.currentTarget.blur();
                      }}
                    />
                  </label>
                )
              );
            })}
            <label className="trd-draw-edit-row">
              <span className="subtle">{t("Note")}</span>
              <input
                type="text"
                className="trd-selected-draw-input"
                aria-label={t("Label")}
                maxLength={80}
                value={drawingLabelDraft}
                placeholder={t("Note")}
                onChange={(e) => setDrawingLabelDraft(e.target.value)}
                onBlur={() => {
                  const trimmed = drawingLabelDraft.trim();
                  if (trimmed !== (selectedDrawing.label ?? "")) {
                    onUpdateDrawingFull?.({
                      ...selectedDrawing,
                      label: trimmed || undefined,
                      updatedAt: Date.now(),
                    });
                  }
                }}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    (e.currentTarget as HTMLInputElement).blur();
                  }
                }}
              />
            </label>
          </div>
        )}
      </div>
      <button
        type="button"
        className="trd-draw-icon-btn is-danger"
        data-testid={`chart-drawing-delete-${tileId}`}
        aria-label={t("Delete drawing")}
        title={t("Delete drawing")}
        disabled={effectiveDrawingsLocked}
        onClick={() => handleDeleteSingleDrawing(selectedDrawing.id)}
      >
        <Trash2 size={12} aria-hidden="true" />
      </button>
      <button
        type="button"
        className="trd-draw-icon-btn"
        aria-label={t("Close")}
        onClick={onClose}
      >
        <X size={12} aria-hidden="true" />
      </button>
    </div>
  );
}
