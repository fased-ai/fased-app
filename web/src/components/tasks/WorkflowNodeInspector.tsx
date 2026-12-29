import { useState } from "react";
import { RouteFields } from "../../pages/AIRoles";
import type { Pin } from "../../ai-routes";
import { Trash2, X } from "../../icons";
import {
  researchNode,
  type WorkflowGraph,
  type UniversalTask,
  type WorkflowNode,
} from "../../tasks";
import { useUI } from "../../ui-preferences";
export function WorkflowNodeInspector({
  task,
  sources = [],
  selectedNode,
  graph,
  mutateGraph,
  tryAddEdge,
  close,
}: {
  selectedNode: WorkflowNode;
  task: UniversalTask;
  sources?: UniversalTask[];
  graph: WorkflowGraph;
  mutateGraph: (updater: (current: WorkflowGraph) => WorkflowGraph) => void;
  tryAddEdge: (source: string, target: string) => void;
  close: () => void;
}) {
  const { t } = useUI();
  const research = researchNode(selectedNode);
  const evidenceId = String(selectedNode.config?.evidenceTask ?? "");
  const eligible = sources.filter(
    (source) =>
      source.goalDomain === "research" &&
      !source.tainted &&
      source.workflowGraph?.nodes.some(
        (n) => researchNode(n) && n.subtype === "classification",
      ) &&
      source.workflowGraph.nodes.some(
        (n) =>
          n.subtype === "fasedscript" &&
          n.config?.venue === task.executionBinding.venue + "_testnet",
      ),
  );

  const pin = {
    connectionRef: String(selectedNode.config?.provider || "").replace(
      /^auto$/,
      "",
    ),
    model: String(selectedNode.config?.model || ""),
  };
  function selectRoute(p: Pin) {
    updateSelectedNode({
      config: {
        ...selectedNode.config,
        provider: p.connectionRef,
        model: p.model,
      },
    });
  }
  const [connectTargetId, setConnectTargetId] = useState("");
  function updateSelectedNode(patch: Partial<WorkflowNode>) {
    mutateGraph((prev) => ({
      ...prev,
      nodes: prev.nodes.map((n) =>
        n.id === selectedNode.id ? { ...n, ...patch } : n,
      ),
    }));
  }

  function updateSelectedNodeConfig(key: string, value: unknown) {
    mutateGraph((prev) => ({
      ...prev,
      nodes: prev.nodes.map((n) =>
        n.id === selectedNode.id
          ? { ...n, config: { ...(n.config ?? {}), [key]: value } }
          : n,
      ),
    }));
  }

  function removeSelectedNode() {
    const id = selectedNode.id;
    mutateGraph((prev) => ({
      ...prev,
      nodes: prev.nodes.filter((n) => n.id !== id),
      edges: prev.edges.filter((e) => e.source !== id && e.target !== id),
    }));
    close();
  }
  const connectableTargets = graph.nodes.filter(
    (n) =>
      n.id !== selectedNode.id &&
      !graph.edges.some(
        (e) => e.source === selectedNode.id && e.target === n.id,
      ),
  );

  return (
    <div className="tsk-canvas-inspector" aria-label={t("Node settings")}>
      <div className="tsk-canvas-insp-fields">
        <label className="tsk-insp-field">
          <span>{t("Label")}</span>
          <input
            type="text"
            value={selectedNode.label}
            onChange={(e) => updateSelectedNode({ label: e.target.value })}
          />
        </label>

        <label className="tsk-insp-field">
          <span>{t("Subtype")}</span>
          <input
            type="text"
            value={selectedNode.subtype ?? ""}
            onChange={(e) => updateSelectedNode({ subtype: e.target.value })}
          />
        </label>

        {selectedNode.kind === "data" &&
        selectedNode.subtype === "world_intel" &&
        graph.nodes.some(researchNode) ? (
          <label className="tsk-insp-field">
            <span>{t("Scheduled World Intel read via MCP")}</span>
            <input
              type="checkbox"
              checked={selectedNode.config?.mcpRead === "get_world_intel"}
              onChange={(e) =>
                updateSelectedNodeConfig(
                  "mcpRead",
                  e.target.checked ? "get_world_intel" : "",
                )
              }
            />
          </label>
        ) : (
          selectedNode.kind === "data" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Venue")}</span>
                <input
                  type="text"
                  value={String(selectedNode.config?.venue ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("venue", e.target.value)
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Symbol")}</span>
                <input
                  type="text"
                  value={String(selectedNode.config?.symbol ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("symbol", e.target.value)
                  }
                />
              </label>
            </>
          )
        )}

        {selectedNode.kind === "condition" &&
          selectedNode.subtype === "dip_filter" && (
            <label className="tsk-insp-field">
              <span>{t("Dip %")}</span>
              <input
                type="number"
                step="0.25"
                min="0.1"
                max="50"
                value={Number(selectedNode.config?.dipPct ?? 2.0)}
                onChange={(e) =>
                  updateSelectedNodeConfig(
                    "dipPct",
                    Number(e.target.value) || 0.5,
                  )
                }
              />
            </label>
          )}

        {selectedNode.kind === "trigger" &&
          selectedNode.subtype === "webhook" && (
            <label className="tsk-insp-field">
              <span>{t("Event filter")}</span>
              <input
                type="text"
                placeholder="webhook.tradingview"
                value={String(
                  selectedNode.config?.eventFilter ?? "webhook.tradingview",
                )}
                onChange={(e) =>
                  updateSelectedNodeConfig("eventFilter", e.target.value)
                }
              />
            </label>
          )}

        {selectedNode.kind === "trigger" &&
          selectedNode.subtype === "news_event" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Category")}</span>
                <input
                  type="text"
                  placeholder="macro, crypto, policy"
                  value={String(selectedNode.config?.category ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("category", e.target.value)
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Catalyst")}</span>
                <input
                  type="text"
                  placeholder="exploit, earnings, regulatory"
                  value={String(selectedNode.config?.catalyst ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("catalyst", e.target.value)
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Min credibility")}</span>
                <input
                  type="number"
                  min="0"
                  max="100"
                  value={Number(selectedNode.config?.minCredibility ?? 65)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "minCredibility",
                      Number(e.target.value) || 0,
                    )
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "trigger" &&
          selectedNode.subtype === "prediction_shift" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Min shift %")}</span>
                <input
                  type="number"
                  step="1"
                  min="1"
                  max="50"
                  value={Number(selectedNode.config?.minShiftPct ?? 10)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "minShiftPct",
                      Number(e.target.value) || 5,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Query")}</span>
                <input
                  type="text"
                  placeholder="FOMC, BTC, ETF"
                  value={String(selectedNode.config?.query ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("query", e.target.value)
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "condition" &&
          selectedNode.subtype === "news_gate" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Min credibility")}</span>
                <input
                  type="number"
                  min="0"
                  max="100"
                  value={Number(selectedNode.config?.minCredibility ?? 70)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "minCredibility",
                      Number(e.target.value) || 0,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Min publishers")}</span>
                <input
                  type="number"
                  min="1"
                  max="20"
                  value={Number(selectedNode.config?.minPublishers ?? 2)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "minPublishers",
                      Number(e.target.value) || 1,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Max age (s)")}</span>
                <input
                  type="number"
                  min="10"
                  max="86400"
                  value={Number(selectedNode.config?.maxAgeSec ?? 300)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "maxAgeSec",
                      Number(e.target.value) || 60,
                    )
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "condition" &&
          selectedNode.subtype === "priced_in_guard" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Max Yes prob")}</span>
                <input
                  type="number"
                  step="0.05"
                  min="0.1"
                  max="0.99"
                  value={Number(selectedNode.config?.maxYesProb ?? 0.9)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "maxYesProb",
                      Number(e.target.value) || 0.9,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Max ATR mult")}</span>
                <input
                  type="number"
                  step="0.25"
                  min="0.5"
                  max="10"
                  value={Number(selectedNode.config?.maxAtrMult ?? 2.5)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "maxAtrMult",
                      Number(e.target.value) || 2.5,
                    )
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "condition" &&
          selectedNode.subtype === "orderflow_confirm" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Side")}</span>
                <select
                  value={String(selectedNode.config?.side ?? "buy")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("side", e.target.value)
                  }
                >
                  <option value="buy">{t("Buy")}</option>
                  <option value="sell">{t("Sell")}</option>
                </select>
              </label>
              <label className="tsk-insp-field">
                <span>{t("Min CVD USD")}</span>
                <input
                  type="number"
                  min="0"
                  value={Number(selectedNode.config?.minAbsCvdUsd ?? 10000)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "minAbsCvdUsd",
                      Number(e.target.value) || 0,
                    )
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "condition" &&
          selectedNode.subtype === "fasedscript" && (
            <>
              {task.goalDomain === "research" && (
                <label className="tsk-insp-field">
                  <span>{t("Market")}</span>
                  <select
                    value={String(selectedNode.config?.venue ?? "")}
                    onChange={(e) =>
                      updateSelectedNodeConfig("venue", e.target.value)
                    }
                  >
                    <option value="">{t("Default")}</option>
                    {selectedNode.config?.venue &&
                    !["hyperliquid_testnet", "lighter_testnet"].includes(
                      String(selectedNode.config.venue),
                    ) ? (
                      <option value={String(selectedNode.config.venue)}>
                        {String(selectedNode.config.venue)}
                      </option>
                    ) : null}
                    <option value="hyperliquid_testnet">
                      Hyperliquid · Testnet
                    </option>
                    <option value="lighter_testnet">Lighter · Testnet</option>
                  </select>
                </label>
              )}
              <label className="tsk-insp-field">
                <span>{t("Script ID")}</span>
                <input
                  type="text"
                  placeholder="ema-rsi-trend"
                  value={String(selectedNode.config?.scriptId ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("scriptId", e.target.value)
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Eval mode")}</span>
                <select
                  value={String(selectedNode.config?.evalMode ?? "bar_close")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("evalMode", e.target.value)
                  }
                >
                  <option value="bar_close">
                    {t("Bar close (non-repainting)")}
                  </option>
                  <option value="live_tick">{t("Live tick")}</option>
                </select>
              </label>
            </>
          )}

        {selectedNode.kind === "condition" &&
          selectedNode.subtype !== "dip_filter" &&
          selectedNode.subtype !== "fasedscript" &&
          selectedNode.subtype !== "news_gate" &&
          selectedNode.subtype !== "priced_in_guard" &&
          selectedNode.subtype !== "orderflow_confirm" && (
            <label className="tsk-insp-field">
              <span>{t("Min urgency")}</span>
              <input
                type="number"
                step="0.05"
                min="0"
                max="1"
                value={Number(selectedNode.config?.minUrgency ?? 0.7)}
                onChange={(e) =>
                  updateSelectedNodeConfig(
                    "minUrgency",
                    Number(e.target.value) || 0,
                  )
                }
              />
            </label>
          )}

        {selectedNode.kind === "action" &&
          selectedNode.subtype === "trade_order" && (
            <>
              {(evidenceId ||
                (task.executionBinding.cluster === "testnet" &&
                  task.executionBinding.symbol === "BTC" &&
                  selectedNode.config?.orderType === "limit")) && (
                <label className="tsk-insp-field">
                  <span>{t("Evidence")}</span>
                  <select
                    value={evidenceId}
                    onChange={(e) => {
                      const config = { ...selectedNode.config };
                      if (e.target.value) {
                        config.evidenceTask = e.target.value;
                        config.side ??= "buy";
                      } else delete config.evidenceTask;
                      updateSelectedNode({ config });
                    }}
                  >
                    <option value="">{t("None")}</option>
                    {evidenceId &&
                      !eligible.some((source) => source.id === evidenceId) && (
                        <option value={evidenceId} disabled>
                          {t("Unavailable")}
                        </option>
                      )}
                    {eligible.map((source) => (
                      <option key={source.id} value={source.id}>
                        {source.name}
                      </option>
                    ))}
                  </select>
                </label>
              )}
              <label className="tsk-insp-field">
                <span>{t("Side")}</span>
                <select
                  value={String(selectedNode.config?.side ?? "buy")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("side", e.target.value)
                  }
                >
                  <option value="buy">{t("Buy")}</option>
                  <option value="sell">{t("Sell")}</option>
                </select>
              </label>
              <label className="tsk-insp-field">
                <span>{t("Notional USD")}</span>
                <input
                  type="number"
                  min="10"
                  step="any"
                  value={String(selectedNode.config?.notionalUsd ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "notionalUsd",
                      Number(e.target.value),
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Order type")}</span>
                <select
                  value={String(selectedNode.config?.orderType ?? "market")}
                  onChange={(e) => {
                    const config = { ...selectedNode.config };
                    delete config.entryPrice;
                    delete config.cancelAfterMinute;
                    updateSelectedNode({
                      config: { ...config, orderType: e.target.value },
                    });
                  }}
                >
                  <option value="market">{t("Market")}</option>
                  <option value="limit">{t("Limit")}</option>
                </select>
              </label>
              {selectedNode.config?.orderType === "limit" &&
                task.executionBinding.cluster === "testnet" &&
                ["hyperliquid", "lighter"].includes(
                  task.executionBinding.venue ?? "",
                ) && (
                  <label className="tsk-insp-field">
                    <span>{t("Cancel after 1 min")}</span>
                    <input
                      type="checkbox"
                      checked={selectedNode.config?.cancelAfterMinute === true}
                      onChange={(e) =>
                        updateSelectedNodeConfig(
                          "cancelAfterMinute",
                          e.target.checked,
                        )
                      }
                    />
                  </label>
                )}
              {selectedNode.config?.orderType === "limit" && (
                <label className="tsk-insp-field">
                  <span>{t("Limit price")}</span>
                  <input
                    type="number"
                    min="0"
                    step="any"
                    value={String(selectedNode.config?.entryPrice ?? "")}
                    onChange={(e) =>
                      updateSelectedNodeConfig(
                        "entryPrice",
                        Number(e.target.value),
                      )
                    }
                  />
                </label>
              )}
            </>
          )}

        {selectedNode.kind === "ai_governor" &&
          selectedNode.subtype === "news_thesis" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Min materiality")}</span>
                <input
                  type="number"
                  min="0"
                  max="100"
                  value={Number(selectedNode.config?.minMateriality ?? 60)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "minMateriality",
                      Number(e.target.value) || 60,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Skeptic veto")}</span>
                <input
                  type="checkbox"
                  checked={Boolean(selectedNode.config?.skeptic)}
                  onChange={(e) =>
                    updateSelectedNodeConfig("skeptic", e.target.checked)
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "action" &&
          selectedNode.subtype === "risk_action" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Risk mode")}</span>
                <select
                  value={String(
                    selectedNode.config?.riskMode ?? "flatten_symbol",
                  )}
                  onChange={(e) =>
                    updateSelectedNodeConfig("riskMode", e.target.value)
                  }
                >
                  <option value="flatten_symbol">{t("Flatten symbol")}</option>
                  <option value="tighten_stops">{t("Tighten stops")}</option>
                  <option value="pause_bots">{t("Pause bots")}</option>
                </select>
              </label>
              <label className="tsk-insp-field">
                <span>{t("Symbol")}</span>
                <input
                  type="text"
                  placeholder="BTC"
                  value={String(selectedNode.config?.symbol ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("symbol", e.target.value)
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "action" &&
          selectedNode.subtype === "polymarket_order" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Market ID")}</span>
                <input
                  type="text"
                  placeholder="poly_fed_cut"
                  value={String(selectedNode.config?.marketId ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("marketId", e.target.value)
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Outcome")}</span>
                <select
                  value={String(selectedNode.config?.outcome ?? "YES")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("outcome", e.target.value)
                  }
                >
                  <option value="YES">YES</option>
                  <option value="NO">NO</option>
                </select>
              </label>
              <label className="tsk-insp-field">
                <span>{t("Notional USD")}</span>
                <input
                  type="number"
                  min="1"
                  value={Number(selectedNode.config?.notionalUsd ?? 50)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "notionalUsd",
                      Number(e.target.value) || 50,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Max spread %")}</span>
                <input
                  type="number"
                  step="0.5"
                  min="0.5"
                  max="25"
                  value={Number(selectedNode.config?.maxSpreadPct ?? 8)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "maxSpreadPct",
                      Number(e.target.value) || 8,
                    )
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "ai_governor" &&
          selectedNode.subtype !== "news_thesis" &&
          (research && selectedNode.config?.isolatedRuntime ? (
            <p className="field-note">
              {t(
                "This Task uses a retired connection method. Create a new Task and review its account and model.",
              )}
            </p>
          ) : (
            <>
              <RouteFields
                pin={pin}
                research={research}
                scheduled
                onPick={selectRoute}
                empty="Use Task model"
              />

              <label className="tsk-insp-field">
                <span>{t("Prompt")}</span>
                <textarea
                  rows={3}
                  value={String(selectedNode.config?.prompt ?? "")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("prompt", e.target.value)
                  }
                />
              </label>
              {!research && (
                <label className="tsk-insp-field">
                  <span>{t("Fail closed")}</span>
                  <input
                    type="checkbox"
                    checked={selectedNode.config?.failClosed !== false}
                    onChange={(e) =>
                      updateSelectedNodeConfig("failClosed", e.target.checked)
                    }
                  />
                </label>
              )}
            </>
          ))}

        {selectedNode.kind === "action" &&
          selectedNode.subtype === "grid_ladder" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Lower price")}</span>
                <input
                  type="number"
                  min="0"
                  step="any"
                  value={Number(selectedNode.config?.lowerPrice ?? 0)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "lowerPrice",
                      Number(e.target.value) || 0,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Upper price")}</span>
                <input
                  type="number"
                  min="0"
                  step="any"
                  value={Number(selectedNode.config?.upperPrice ?? 0)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "upperPrice",
                      Number(e.target.value) || 0,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Levels")}</span>
                <input
                  type="number"
                  min="2"
                  max="20"
                  value={Number(selectedNode.config?.levels ?? 6)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "levels",
                      Math.min(20, Math.max(2, Number(e.target.value) || 6)),
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Total USD")}</span>
                <input
                  type="number"
                  min="10"
                  value={Number(selectedNode.config?.totalUsd ?? 1000)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "totalUsd",
                      Number(e.target.value) || 1000,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Bias")}</span>
                <select
                  value={String(selectedNode.config?.side ?? "neutral")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("side", e.target.value)
                  }
                >
                  <option value="neutral">{t("Neutral")}</option>
                  <option value="buy">{t("Long")}</option>
                  <option value="short">{t("Short")}</option>
                </select>
              </label>
            </>
          )}

        {selectedNode.kind === "action" &&
          selectedNode.subtype === "dca_buy" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Amount USD")}</span>
                <input
                  type="number"
                  min="10"
                  value={Number(selectedNode.config?.amountUsd ?? 100)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "amountUsd",
                      Number(e.target.value) || 100,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Dip %")}</span>
                <input
                  type="number"
                  min="0.1"
                  step="0.1"
                  value={Number(selectedNode.config?.dipPct ?? 2.0)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "dipPct",
                      Number(e.target.value) || 2.0,
                    )
                  }
                />
              </label>
            </>
          )}

        {selectedNode.kind === "action" &&
          selectedNode.subtype === "twap_order" && (
            <>
              <label className="tsk-insp-field">
                <span>{t("Side")}</span>
                <select
                  value={String(selectedNode.config?.side ?? "buy")}
                  onChange={(e) =>
                    updateSelectedNodeConfig("side", e.target.value)
                  }
                >
                  <option value="buy">{t("Buy")}</option>
                  <option value="sell">{t("Sell")}</option>
                </select>
              </label>
              <label className="tsk-insp-field">
                <span>{t("Total USD")}</span>
                <input
                  type="number"
                  min="10"
                  value={Number(selectedNode.config?.totalUsd ?? 500)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "totalUsd",
                      Number(e.target.value) || 500,
                    )
                  }
                />
              </label>
              <label className="tsk-insp-field">
                <span>{t("Slices")}</span>
                <input
                  type="number"
                  min="2"
                  max="24"
                  value={Number(selectedNode.config?.slices ?? 6)}
                  onChange={(e) =>
                    updateSelectedNodeConfig(
                      "slices",
                      Math.min(24, Math.max(2, Number(e.target.value) || 6)),
                    )
                  }
                />
              </label>
            </>
          )}

        {connectableTargets.length > 0 && (
          <div className="tsk-insp-connect">
            <label className="tsk-insp-field">
              <span>{t("Connect to")}</span>
              <select
                value={connectTargetId}
                onChange={(e) => setConnectTargetId(e.target.value)}
              >
                <option value="">{t("Select target node")}</option>
                {connectableTargets.map((n) => (
                  <option key={n.id} value={n.id}>
                    {n.label}
                  </option>
                ))}
              </select>
            </label>
            <button
              type="button"
              className="wt-btn-soft"
              disabled={!connectTargetId}
              onClick={() => {
                tryAddEdge(selectedNode.id, connectTargetId);
                setConnectTargetId("");
              }}
            >
              {t("Add")}
            </button>
          </div>
        )}
      </div>

      <div className="tsk-canvas-insp-actions">
        {graph.nodes.length > 1 && (
          <button
            type="button"
            className="f-icon-btn"
            aria-label={t("Remove node")}
            title={t("Remove node")}
            onClick={removeSelectedNode}
          >
            <Trash2 size={14} aria-hidden="true" />
          </button>
        )}
        <button
          type="button"
          className="f-icon-btn"
          aria-label={t("Close inspector")}
          onClick={() => close()}
        >
          <X size={14} aria-hidden="true" />
        </button>
      </div>
    </div>
  );
}
