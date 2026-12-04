import { useEffect, type FormEvent, type RefObject } from "react";
import { ArrowUp, Mic, MicOff, Plug, Square, Zap } from "../../icons";
import {
  AIModelPicker,
  ConnectionPicker,
} from "../../pages/AIConnectionPickers";
import type { Connection } from "../../ai-connection";
import { useUI } from "../../ui-preferences";
import type { ChatModelDraft } from "../../workspace";

export function ChatComposer({
  value,
  loading,
  streaming,
  toolsEnabled,
  modelMenuRef,
  modelSummaryLabel,
  activeConnectionRef,
  activeModel,
  connection,
  voiceSupported,
  voiceListening,
  onChange,
  onSubmit,
  onToggleTools,
  onModelSelect,
  onOpenProviders,
  onToggleVoice,
  onStopStreaming,
}: {
  value: string;
  loading: boolean;
  streaming: boolean;
  toolsEnabled: boolean;
  modelMenuRef: RefObject<HTMLDetailsElement | null>;
  modelSummaryLabel: string;
  activeConnectionRef: string;
  activeModel: string;
  connection: Connection | null;
  voiceSupported: boolean;
  voiceListening: boolean;
  onChange: (next: string) => void;
  onSubmit: (e: FormEvent) => void;
  onToggleTools: () => void;
  onModelSelect: (sel?: ChatModelDraft) => void;
  onOpenProviders: () => void;
  onToggleVoice: () => void;
  onStopStreaming: () => void;
}) {
  const { t } = useUI();

  useEffect(() => {
    const closeIfOutside = (e: PointerEvent) => {
      const el = modelMenuRef.current;
      if (el?.open && !el.contains(e.target as Node)) {
        el.open = false;
      }
    };
    const closeOnEscape = (e: KeyboardEvent) => {
      const el = modelMenuRef.current;
      if (e.key === "Escape" && el?.open) {
        e.preventDefault();
        el.open = false;
        el.querySelector("summary")?.focus();
      }
    };
    document.addEventListener("pointerdown", closeIfOutside);
    document.addEventListener("keydown", closeOnEscape);
    return () => {
      document.removeEventListener("pointerdown", closeIfOutside);
      document.removeEventListener("keydown", closeOnEscape);
    };
  }, [modelMenuRef]);

  return (
    <form className="chat-message-form cht-composer" onSubmit={onSubmit}>
      <label className="chat-input">
        <span>{t("Message")}</span>
        <textarea
          name="message"
          aria-label={t("Message")}
          placeholder={t("Message your agent…")}
          disabled={loading}
          required
          maxLength={32000}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          onKeyDown={(e) => {
            if (
              e.key === "Enter" &&
              !e.shiftKey &&
              !e.nativeEvent.isComposing &&
              !e.repeat
            ) {
              e.preventDefault();
              e.currentTarget.form?.requestSubmit();
            }
          }}
        />
      </label>

      <div className="chat-composer-toolbar cht-composer-toolbar">
        <details ref={modelMenuRef} className="reply-model-menu cht-model-menu">
          <summary aria-label={t("Reply model")} title={modelSummaryLabel}>
            {modelSummaryLabel}
          </summary>
          <div className="reply-model-panel cht-model-panel">
            <ConnectionPicker
              value={activeConnectionRef}
              onChange={(ref) => {
                const account =
                  connection?.connections?.find((a) => a.ref === ref) ??
                  (connection?.ref === ref ? connection : null);
                const nextModel =
                  account?.catalog?.models.find(
                    (item) =>
                      item.connectionRef === ref &&
                      item.selectable &&
                      item.recommended,
                  ) ??
                  account?.catalog?.models.find(
                    (item) => item.connectionRef === ref && item.selectable,
                  );
                onModelSelect({
                  connectionRef: ref,
                  model: ref ? (nextModel?.id ?? "") : "",
                });
              }}
            />
            <AIModelPicker
              value={activeModel}
              connectionRef={activeConnectionRef}
              onChange={(next) =>
                onModelSelect({
                  connectionRef: activeConnectionRef,
                  model: next,
                })
              }
            />
            <div className="cht-model-panel-actions">
              <button
                type="button"
                className="cht-model-action"
                onClick={() => {
                  onModelSelect(undefined);
                  if (modelMenuRef.current) modelMenuRef.current.open = false;
                }}
              >
                {t("Use agent default")}
              </button>
              <button
                type="button"
                className="cht-model-action is-primary"
                onClick={() => {
                  if (modelMenuRef.current) modelMenuRef.current.open = false;
                  onOpenProviders();
                }}
              >
                {t("Manage providers")}
              </button>
            </div>
          </div>
        </details>

        <button
          type="button"
          className={`cht-tools-chip ${toolsEnabled ? "is-on" : ""}`}
          aria-pressed={toolsEnabled}
          onClick={onToggleTools}
        >
          <Zap size={13} aria-hidden="true" />
          <span>{t("Tools")}</span>
        </button>

        <button
          type="button"
          className="wt-icon-btn cht-provider-btn"
          aria-label={t("Providers")}
          title={t("Providers")}
          onClick={onOpenProviders}
        >
          <Plug size={15} aria-hidden="true" />
        </button>
      </div>

      <div className="composer-actions cht-composer-actions">
        {voiceSupported && !streaming && (
          <button
            type="button"
            className={`wt-icon-btn cht-voice-btn ${voiceListening ? "is-listening" : ""}`}
            aria-label={voiceListening ? t("Stop recording") : t("Voice input")}
            title={voiceListening ? t("Stop recording") : t("Voice input")}
            aria-pressed={voiceListening}
            disabled={loading}
            onClick={onToggleVoice}
          >
            {voiceListening ? (
              <MicOff size={15} aria-hidden="true" />
            ) : (
              <Mic size={15} aria-hidden="true" />
            )}
          </button>
        )}

        {streaming ? (
          <button
            type="button"
            className="composer-submit cht-stop-btn"
            aria-label={t("Stop")}
            title={t("Stop")}
            onClick={onStopStreaming}
          >
            <Square size={14} aria-hidden="true" />
          </button>
        ) : (
          <button
            type="submit"
            className="composer-submit cht-send-btn"
            aria-label={t("Send")}
            title={t("Send")}
            disabled={!value.trim()}
          >
            <ArrowUp size={18} aria-hidden="true" />
          </button>
        )}
      </div>
    </form>
  );
}
