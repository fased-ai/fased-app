package core

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/fased-ai/fased-app/internal/custody"
)

// A request reaching the right endpoint cannot prove which package owns it.
func TestAdapterOwnership(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("missing Core sources", err)
	}
	storeMethods, internalImports, coreLines := 0, 0, 0
	// Account for the reviewed recovery and supervision boundary separately.
	// Do not let reductions here create room for unrelated adapter growth.
	recoveryLines, recoveryImports := 0, 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		set := token.NewFileSet()
		f, err := parser.ParseFile(set, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		recovery := strings.HasPrefix(name, "retirement") || slices.Contains([]string{"backup_v2.go", "restore_evidence.go", "sqlite_health.go", "system_admin.go", "update_status.go", "worker_health.go"}, name)
		if recovery {
			recoveryLines += set.File(f.Pos()).LineCount()
		} else {
			coreLines += set.File(f.Pos()).LineCount()
		}
		// SubmitSignedOrder also exists on the independent Polymarket client.
		importsVenue := false
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, "\"")
			if strings.HasPrefix(path, "github.com/fased-ai/fased-app/internal/") {
				if recovery {
					recoveryImports++
				} else {
					internalImports++
				}
			}
			if path == "github.com/fased-ai/fased-app/internal/news" || path == "github.com/fased-ai/fased-app/internal/decision" {
				t.Errorf("%s still depends directly on %s", name, path)
			}
			if strings.HasSuffix(path, "/hyperliquid") || strings.HasSuffix(path, "/lighter") {
				importsVenue = true
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.KeyValueExpr:
				if key, ok := node.Key.(*ast.Ident); ok && key.Name == "SOLPrice" && name == "solana_triggers.go" {
					if _, inline := node.Value.(*ast.FuncLit); inline {
						t.Error("use Wallets SOL pricing instead of a second Core price reader")
					}
				}
			case *ast.CompositeLit:
				if sel, ok := node.Type.(*ast.SelectorExpr); ok && (sel.Sel.Name == "ModifyTerms" || sel.Sel.Name == "HyperliquidLeverageRequest") {
					t.Errorf("%s builds venue terms %s", name, sel.Sel)
				}
				if sel, ok := node.Type.(*ast.SelectorExpr); ok && (sel.Sel.Name == "PolymarketApprovalRequest" || sel.Sel.Name == "PolymarketRedeemRequest") {
					t.Errorf("%s constructs signer request %s", name, sel.Sel)
				}
			case *ast.BasicLit:
				switch node.Value {
				case `"lighter_user:"`, `"hl_user:"`:
					t.Errorf("%s parses a private venue stream", name)
				case `"jupiter.swap"`:
					if name == "jupiter_quote.go" {
						t.Error("Core still builds swap signer request")
					}
				case `"clearinghouseState"`, `"userFills"`, `"https://api.hyperliquid.xyz/info"`:
					t.Errorf("%s still constructs a Hyperliquid info request %s", name, node.Value)
				}
			case *ast.FuncDecl:
				if node.Recv != nil {
					if ptr, ok := node.Recv.List[0].Type.(*ast.StarExpr); ok {
						if ident, ok := ptr.X.(*ast.Ident); ok && ident.Name == "Store" {
							storeMethods++
						}
					}
				}
				switch node.Name.Name {
				case "loadedMarketDataService", "loadedWorldIntelService", "openMcpClientService", "openQuantLabService", "remoteOwner", "markRemoteSignedOut", "clearRemoteSignedOut":
					t.Errorf("%s retains displaced Store adapter %s", name, node.Name)
				case "lookupPreparedCustodyPlan", "storePreparedCustodyPlan", "deletePreparedCustodyPlan":
					t.Errorf("%s retains a second signer review cache", name)
				case "executeBoundLighterSign", "writeHyperliquidExecError":
					t.Errorf("%s owns venue-specific preparation or response handling %s", name, node.Name)
				case "parseDraftStrategyArgs", "parseDraftLabScriptArgs":
					t.Errorf("%s retains agent strategy or script validation %s", name, node.Name)
				case "runAgentV2Loop", "ResolveAgentV2ApprovalWithSecret", "RunAgentV2Turn", "RunAgentV2SideQuestion":
					t.Errorf("%s retains agent turn orchestration %s", name, node.Name)
				case "resolveDefaultSolanaTrackMint", "isSolanaStableMint", "normalizeTelegramSymbol", "supportedSecretCardProvider", "validateAgentV2Images", "sanitizeAgentV2HiddenContext", "parseDraftTradeModify", "parseDraftTradeCancel", "parseDraftPositionClose", "parseDraftHLLeverage", "parseDraftSwapArgs", "parseSaveMemoryArgs":
					t.Errorf("%s retains domain input rules %s", name, node.Name)
				case "resolveSolanaSwapToken", "fetchMarketJSON", "fetchWebSearchJSON", "computeEffectivePrice", "lookupKnownMarketToken", "extractWebTitleAndText":
					t.Errorf("%s retains read tool policy %s", name, node.Name)
				case "loadPolymarketL2DocLocked", "GetPolymarketL2Status", "DerivePolymarketL2Credentials", "ListPolymarketPositions", "CheckPolymarketPolygonReadiness", "CancelPolymarketOrder":
					t.Errorf("%s retains prediction execution or credential records: %s", name, node.Name)
				case "defaultDataPluginsCatalog", "mergePluginDefaults", "TestDataPlugin", "UpdateDataPlugin", "loadDataPluginsLocked", "writeDataPluginsLocked":
					t.Errorf("%s retains provider settings or probes: %s", name, node.Name)
				case "deployHubPackageWithOptions", "pauseAndTaintTasksUsingScript", "serializeTaskNonCustodialPayload", "exportTaskAsHubPackageWithOptions", "buildAnonymizedPaperProof":
					t.Errorf("%s retains Hub deployment or export: %s", name, node.Name)
				case "CompactThread", "summarizeV2Messages", "DecideApproval", "AppendMessage", "CreateThread":
					t.Errorf("%s retains agent history or approval writes: %s", name, node.Name)
				case "runNewsEventStudyForCore", "highImpactCalendarReleaseUnix", "fetchOneHeliusProjectUsage", "saveHeliusProjectsLocked", "ChangeHeliusProject", "UpsertHeliusProject":
					t.Errorf("%s retains research or provider-specific logic: %s", name, node.Name)
				case "tradeMarketVenueFromCtx", "withTradeMarketVenue", "readTopOfBookForTrade", "orderBookForReview":
					t.Errorf("%s still owns market reads %s", name, node.Name)
				case "buildFixtureJupiterSwapInstruction", "tryJupiterV2Build", "verifySolanaTreasuryFeeATA", "resolveVerifiedSolanaPlatformFee", "syncCustodyGlobalFreeze":
					t.Errorf("%s still owns execution policy %s", name, node.Name)
				case "worldIntelAIComplete", "syncUnifiedJournal", "matchHyperliquidRoundTrips", "matchLighterRoundTrips", "collectSolanaSwapJournalEntries", "collectPolymarketJournalEntries", "BuildTaxExportCSV", "BuildWalletSolanaPnL", "confirmedWalletMarkers", "worldIntelMarketSnapshots", "runScheduledXListCycle", "worldIntelCloudTriage":
					t.Errorf("%s still owns accounting or intelligence policy %s", name, node.Name)
				case "validateAgentProfileInput", "CreateAgentProfile", "GetAgentProfile", "buildAgentV2Instructions", "detectModelSwitch", "buildModelHandoffNote", "resolveAgentV2Provider", "parseResponsesV2SSE", "streamProviderV2", "exchangeProviderSignIn", "validateOIDCIDToken", "CreateMemory", "ListPinnedMemories", "SearchMemories", "registerTurn", "resolveLease", "executeLeaseTool", "ValidateAndMeterMCPToken", "isEgressToolBlockedWhenTainted", "selectPromptMemories":
					t.Errorf("%s still owns AI policy or state %s", name, node.Name)
				case "parseDraftTaskV2Args", "parseDraftTaskControlArgs", "acceptTaskObservation", "runWalletAutoSweepTask", "executeTaskWorkflowGraph", "evalWorkflowFasedScriptCondition", "queueWorkflowOrderApproval", "reviewWorkflowOrder", "executeWorkflowOrderApproval", "EvaluateTaskReflection", "runTaskTradingCore", "evalNewsRiskActionNode", "evaluateFasedScriptBot", "runTaskDomainCore", "runTaskAIGovernorWithOptions":
					t.Errorf("%s still owns workflow execution %s", name, node.Name)
				case "marketDataProviderKey", "pluginIDsForMarketVenue", "effectiveMarketVenue", "resolveRecorderVenue", "resumeMarketRecorderIfEnabled", "parseStreamSubsParam", "runMarketTopic", "subscribeMarket":
					t.Errorf("%s still owns market data policy %s", name, node.Name)
				case "GetPolymarketWalletConfig", "SavePolymarketWalletConfig", "addressBookPath", "addressLookalikeMatch", "readCustodyWalletBalanceSnapshot", "prepareBatchDisperse", "prepareBatchConsolidate", "prepareBatchSolanaSwap", "getCachedWalletBalance", "PrepareSolanaBridge", "BuildEVMBridgeSendRequest", "PrepareHyperliquidBridgeDeposit", "loadWatchedWalletsLocked":
					t.Errorf("%s still owns wallet rules or state %s", name, node.Name)
				case "defaultServiceFactories", "openStoreWithServices", "closeHubService", "loadedSolTokens":
					t.Errorf("%s retains obsolete service adapter %s", name, node.Name)
				case "privateDir", "readPrivateFile", "DeleteVenueAccount", "CancelVenueAccountOrderForVault":
					t.Errorf("%s retains displaced forwarding path %s", name, node.Name)
				case "checkVenueRisk", "nativeOrders", "dispatchSolana", "checkCancelFreeze", "guardLiveOrder", "checkPredictionExposure", "reviewPredictionWallet", "prepareLivePolymarketOrder", "emitVerifiedFill", "emitLiveFill", "recordExternalFillLossOnce", "swapAuthority":
					t.Errorf("%s still owns financial decision %s", name, node.Name)
				case "dispatchHyperliquid", "dispatchLighter", "prepareHLOrderAction", "prepareLighterOrderAction",
					"modifyLiveHyperliquidOrder", "modifyLiveLighterOrder", "cancelLiveHyperliquidOrder", "cancelLiveLighterOrder", "hlStreamOrderBinding",
					"handleBoundHLNotifications", "handleLighterUserStreamNotifications":
					t.Errorf("%s still owns %s", name, node.Name)
				}
			case *ast.CallExpr:
				if sel, ok := node.Fun.(*ast.SelectorExpr); ok {
					switch sel.Sel.Name {
					case "SyncWorldIntelSourceState", "ActivateSourcePacks", "ToggleSourcePack", "UpsertExternalJournalEntry", "PaperEntry", "ListJournal":
						if name == "worldintel.go" || name == "trade.go" || name == "desk.go" {
							t.Errorf("Core still owns projection %s in %s", sel.Sel.Name, name)
						}

					case "SecretCardProvider", "TestAICredential", "ValidateChatRoute", "ParseMemoryDraft", "SharedSearch", "HasScope", "ToolDefinitions", "Resolve":
						switch name {
						case "agent_v2_secret_card.go", "agent_v2_http.go", "agent_tools.go", "agent_mcp.go", "worldintel_v2.go", "workflow_host.go", "automation.go":
							t.Errorf("%s still owns AI policy via %s", name, sel.Sel.Name)
						}
					case "UpdatePolicy", "DeleteWallet", "WithRemovalDigest", "RemovalBalance", "Funded":
						if name == "wallets.go" {
							t.Errorf("wallet lifecycle decision %s still in HTTP handler at offset %d", sel.Sel.Name, node.Pos())
						}
					case "BuildClusters", "ListAnalysesForStories":
						if name == "worldintel.go" {
							t.Errorf("Core still assembles world intelligence via %s", sel.Sel)
						}
					case "ValidConnectionRef", "ValidProviderModelID", "IsDraftScope":
						if strings.HasPrefix(name, "agent_") {
							t.Errorf("%s still owns route or memory policy via %s", name, sel.Sel)
						}
					case "CreateToolCall", "CreateApproval":
						if name == "workflow_host.go" || name == "agent_mcp.go" {
							t.Errorf("%s still writes partial approvals via %s", name, sel.Sel)
						}
					case "SubscribeMulti", "NewFeed", "InferNotificationSource", "ValidateWorkflowGraph", "GetTemplate", "UpdateTask", "RunWebhook", "ActiveMacroWindow", "ActiveMacroBlackout":
						if name == "tasks_http.go" || name == "automation.go" || name == "agent_trade_tools_pr5d4.go" {
							t.Errorf("%s still owns task decisions via %s", name, sel.Sel)
						}
					case "ListWallets", "ListEVMWallets":
						if !strings.Contains(name, "mining") {
							t.Errorf("%s duplicates wallet discovery", name)
						}
					case "CheckVenueRisk", "ApprovePolymarketContracts", "SignEVMTypedData", "RedeemPolymarketPosition":
						if name == "trade.go" || name == "predictions_l2.go" || name == "evm_wallets.go" {
							t.Errorf("%s still owns %s", name, sel.Sel)
						}
					}
				}
			case *ast.SelectorExpr:
				switch node.Sel.Name {
				case "PrepareEscrow", "CancelAccount", "CloseDraft", "CancelPlan", "ClosePaperPosition", "GetSolanaTrigger":
					if name == "agent_trade_tools_pr5d4.go" || node.Sel.Name == "PrepareEscrow" && name == "solana_triggers.go" {
						t.Errorf("%s still selects cancellation or execution via %s", name, node.Sel)
					}
				case "SaveWorkflowGraph":
					if call, ok := node.X.(*ast.Ident); ok && call.Name == "store" {
						t.Errorf("%s bypasses graph lifecycle", name)
					}
				case "PromoteRevision", "RollbackRevision", "ClaimOrder", "ClaimTaskSignal", "RecordReflection", "ResolveOrder", "RecordPaperReview":
					t.Errorf("%s still writes task decisions %s", name, node.Sel)
				case "TopicSnapshot", "ParseHistoryQuery", "ParseHistoryWindow", "QueryFootprint", "SolanaRateLimited", "GetCandlesWithOptions", "GetTradesWithPool", "ListInstruments", "EffectiveVenue", "GetAllMids", "GetOrderBook", "GetFootprint", "GetCandles", "ComputeTPOProfile", "GetOrderbookHeatmap", "GetCrossExchangeComposite", "QueryLiquidations":
					if name == "marketdata.go" || name == "market_recorder_http.go" || name == "stream_ws.go" {
						t.Errorf("%s still selects market source, history or subscription via %s", name, node.Sel)
					}
				case "RecorderVenue":
					if name == "market_recorder_http.go" {
						t.Errorf("%s still resolves recording source", name)
					}
				case "AcquireFeed", "AcquireAllMids", "AcquireLiquidations", "MarkIntervalActive", "TransformCandles", "DecisionCandles":
					t.Errorf("%s still controls provider subscriptions or replay %s", name, node.Sel)
				case "GetWallet", "GetEVMWallet", "ReconcileLedgerEntry", "CreateNativeWalletWithOptions", "AttachExternalWallet", "CreateNativeEVMWallet", "AttachWatchEVMWallet", "EVMPolicyProof", "UpdateEVMPolicy", "ImportEncryptedRecovery", "ImportEVMEncryptedRecovery":
					if name == "wallets.go" || name == "evm_wallets.go" {
						t.Errorf("%s bypasses Wallets via %s", name, node.Sel)
					}
				case "ForRemovalBalance", "FetchBalance", "FetchEVMBalance", "ExportRawKeyMaterial", "ExportEVMRawPrivateKey", "SealedAgentKey", "AgentPrivateKey", "LighterPrivateKey", "ExecuteNativeReview", "SubmitHardwareSignedReview", "SendEVMTransfer", "PlanWalletSweep":
					t.Errorf("%s still handles wallet secrets or dispatch %s", name, node.Sel)
				case "HLPrepKindLeverage", "LTPrepKindLeverage", "PrepareHLOrderAction", "PrepareLighterOrderAction", "ExecuteNativeHLBatchOrder", "ExecuteNativeLighterOrder", "ExecutePreparedHLModify", "ExecutePreparedLighterModify", "ResolveHyperliquidCustodyV2Account", "ResolveLighterCustodyV2Account", "HLLeverageRequestFingerprint", "LighterRoute", "BatchReview", "PrepareHLLeverageAction", "ExecutePreparedHLLeverage", "PrepareLighterLeverageAction", "HLPrepKindModify", "LTPrepKindModify":
					t.Errorf("%s still owns a venue adapter decision %s", name, node.Sel)
				case "NewTestnetExecutionClient", "NewMainnetCappedExecutionClient", "ResolveHyperliquidExecVault", "OrderTarget", "FetchLighterAccountPositions", "FetchLighterAccountOpenOrders", "FetchLighterAccountOrderHistory", "FetchLighterAccountFills", "FetchLighterAccountFunding", "FetchLighterAccountPortfolio":
					t.Errorf("%s still owns venue client, query or cancel selection %s", name, node.Sel)
				case "SubmitSignedOrder":
					if importsVenue {
						t.Errorf("%s still submits venue orders", name)
					}
				case "RegisterBatchManifest", "ExecutePrepared", "ExecuteEscrow", "ExecuteNativeOrders", "ExecuteAmendments", "ExecutePrediction", "BuildOrderIntent", "SubmitSwap", "ReconcileOnchainSolanaTriggers", "ReconcileVenueReceipt", "ReconcileFills", "ReconcilePrediction":
					t.Errorf("%s still controls execution or recovery %s", name, node.Sel)
				case "RegisterHyperliquidAgentKey", "RegisterLighterAPIKey", "UpdateHyperliquidAgentKeyPolicy", "UpdateLighterAPIKeyPolicy",
					"SubmitSignedCancel", "FetchSubAccounts", "BuildApproveBuilderFeePayload", "LighterFeeTick",
					"LighterMarginModeCross", "NormalizeLighterSymbol", "EffectiveHyperliquidBuilderFee",
					"EffectiveLighterIntegratorFee", "AttachLighterL1Sig", "SignLighterAuthToken",
					"SignLighterChangePubKey", "SignLighterApproveIntegrator",
					"HyperliquidApproveBuilderFeeStructHash", "HyperliquidWithdrawStructHash",
					"HyperliquidApproveAgentStructHash", "HyperliquidUsdClassTransferStructHash",
					"FetchUserFills", "FetchUserFillsByTime", "FetchAccountTrades":
					t.Errorf("%s still chooses venue protocol %s", name, node.Sel)
				}
			}
			return true
		})
	}
	if recoveryLines > 3202 || recoveryImports > 20 {
		t.Errorf("recovery and supervision lines %d/3202, internal file imports %d/20", recoveryLines, recoveryImports)
	}
	if coreLines > 22935 {
		t.Errorf("other Core production lines %d/22935", coreLines)
	}
	if internalImports > 221 {
		t.Errorf("other Core internal file imports %d/221", internalImports)
	}
	if storeMethods > 226 {
		t.Errorf("Core has %d pointer Store methods, Stage N ceiling is 226", storeMethods)
	}
}

type venueTokenSigner struct {
	custody.Backend
	calls int
}

func (s *venueTokenSigner) SignLighterAuthToken(_ context.Context, _ string, deadline int64) (custody.LighterAuthTokenResult, error) {
	s.calls++
	return custody.LighterAuthTokenResult{Token: "fixture", DeadlineUnixSec: deadline, AccountIndex: 7, ApiKeyIndex: 3, PublicKeyHex: "aabb"}, nil
}

func TestAdapterOwnershipLighterScope(t *testing.T) {
	s := fixtureStore(t)
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "L", Venue: "lighter", AccountType: "lighter_api", Network: "paper", LighterAccountIndex: 7, LighterApiKeyIndex: 3, LighterPublicKeyHex: "aabb"}}
	if _, err := s.lt.ResolveLighterOrderIntegratorAttrs(t.Context(), rec, false); err == nil {
		t.Error("paper accepted as a fee-free venue")
	}
	signer := new(venueTokenSigner)
	for _, net := range []string{"testnet", "testnet", "mainnet"} {
		rec.Network = net
		if _, err := s.lt.LighterAuthTokenForAccount(t.Context(), signer, rec); err != nil {
			t.Fatal(err)
		}
	}
	if signer.calls != 2 {
		t.Errorf("required a separate auth token for each network, signed %d times", signer.calls)
	}
	rec.LighterApiKeyIndex++
	if _, err := s.lt.LighterAuthTokenForAccount(t.Context(), signer, rec); err == nil {
		t.Error("token for another key accepted")
	}
}

func TestAdapterOwnershipWorkspaceReset(t *testing.T) {
	s := fixtureStore(t)
	rec := venueAccountRecord{VenueAccountPublic: VenueAccountPublic{ID: "L", Venue: "lighter", AccountType: "lighter_api", Network: "testnet", LighterAccountIndex: 7, LighterApiKeyIndex: 3, LighterPublicKeyHex: "aabb"}}
	signer := new(venueTokenSigner)
	get := func() {
		if _, err := s.lt.LighterAuthTokenForAccount(t.Context(), signer, rec); err != nil {
			t.Fatal(err)
		}
	}
	get()
	s.hl.RecordHyperliquidLeverageSynced("H", "", "BTC", 2, true)
	if err := s.closeWorkspaceServices(); err != nil {
		t.Fatal(err)
	}
	get()
	if signer.calls != 2 {
		t.Error("auth token survived workspace reset")
	}
	if !s.hl.NeedsHyperliquidLeverageSync("H", "", "BTC", 2, "cross") {
		t.Error("leverage cache survived workspace reset")
	}
}

// Include platform and release files skipped by the current build. A domain
// cannot reach the application indirectly through its host adapters.
func TestStep312Ownership(t *testing.T) {
	const prefix = "github.com/fased-ai/fased-app/internal/"
	host := map[string]bool{"connection": true, "desktop": true, "hostprep": true, "localinstall": true, "privateaccess": true}
	deps := map[string][]string{}
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" || entry.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		pkg := strings.TrimPrefix(filepath.ToSlash(filepath.Dir(path)), "../")
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, i := range f.Imports {
			name, err := strconv.Unquote(i.Path.Value)
			if err != nil {
				return err
			}
			to, ok := strings.CutPrefix(name, prefix)
			if !ok {
				continue
			}
			owner, _, _ := strings.Cut(pkg, "/")
			target, _, _ := strings.Cut(to, "/")
			if !host[pkg] && (host[target] || target == "core" && pkg != "core") {
				t.Errorf("reverse dependency %s -> %s", path, to)
			}
			if owner == "fillevent" || owner == "decision" || owner == "auth" {
				t.Errorf("independent contract %s imports %s", path, to)
			}
			if !slices.Contains(deps[pkg], to) {
				deps[pkg] = append(deps[pkg], to)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(deps["core"]) == 0 || len(deps["tasks"]) == 0 {
		t.Fatal("missing module graph")
	}
	state := map[string]int{}
	var check func(string)
	check = func(pkg string) {
		if state[pkg] == 1 {
			t.Fatalf("cycle through %s", pkg)
		}
		if state[pkg] == 2 {
			return
		}
		state[pkg] = 1
		for _, dep := range deps[pkg] {
			check(dep)
		}
		state[pkg] = 2
	}
	for pkg := range deps {
		check(pkg)
	}
	direct := map[string][]string{
		"hub": {"agents", "trade"}, "dataplugins": {"tradeaccounts"},
		"desk":      {"hyperliquid", "lighter", "predictions"},
		"providers": {"news"}, "worldintel": {"localprovider"},
		"telegram": {"netguard"}, "tradeexec": {"netguard"},
	}
	edges := 0
	for pkg, imports := range deps {
		edges += len(imports)
		// Count the three reviewed installation and backup edges separately
		// so removing one cannot silently authorize a different dependency.
		for _, dep := range imports {
			if pkg == "localinstall" && (dep == "custody" || dep == "hostprep/fedora") || pkg == "desktop" && dep == "backup" {
				edges--
			}
		}
		owner, _, _ := strings.Cut(pkg, "/")
		for _, dep := range imports {
			target, _, _ := strings.Cut(dep, "/")
			if slices.Contains(direct[owner], target) {
				t.Errorf("%s still imports %s directly", pkg, dep)
			}
		}
	}
	if edges > 227 || len(deps["core"]) > 37 {
		t.Errorf("other internal edges %d/227, direct Core dependencies %d/37", edges, len(deps["core"]))
	}
	// Include nested producers even if no file in the top-level package imports them.
	blocked := map[string][]string{
		"tradeexec":     {"tasks", "workflows", "agents", "portfolio", "desk", "wallets"},
		"wallets":       {"tasks", "workflows", "agents", "portfolio", "desk"},
		"tradeaccounts": {"tasks", "workflows", "agents", "tradeexec", "wallets", "portfolio", "desk"},
		"desk":          {"tasks", "workflows", "portfolio", "agents"},
		"portfolio":     {"tasks", "workflows", "desk", "agents"},
		"tasks":         {"trade", "workflows", "tradeexec", "tradeaccounts", "custody", "wallets", "providers", "agents"},
		"trade":         {"tasks", "workflows", "tradeexec", "tradeaccounts", "custody", "wallets", "providers", "agents"},
		"automation":    {"trade", "tradeexec", "tasks", "workflows", "portfolio", "desk"},
		"worldintel":    {"automation", "trade", "tradeexec", "tasks", "workflows", "portfolio", "desk"},
		"marketdata":    {"automation", "worldintel", "providers", "agents", "portfolio", "desk", "trade", "tradeexec", "tradeaccounts", "tasks", "workflows", "custody", "wallets"},
		"agents":        {"providers", "tasks", "workflows", "trade", "tradeexec", "custody", "wallets"},
		"custody":       {"trade", "tradeaccounts", "tradeexec", "wallets", "tasks", "workflows"},
		"accounting":    {"portfolio", "tradeexec", "tasks", "workflows"},
	}
	for root, forbidden := range blocked {
		seen := map[string]bool{}
		var visit func(string)
		visit = func(pkg string) {
			if seen[pkg] {
				return
			}
			seen[pkg] = true
			for _, dep := range deps[pkg] {
				to, _, _ := strings.Cut(dep, "/")
				if slices.Contains(forbidden, to) {
					t.Errorf("%s reaches %s via %s", root, dep, pkg)
				}
				visit(dep)
			}
		}
		for pkg := range deps {
			if owner, _, _ := strings.Cut(pkg, "/"); owner == root {
				visit(pkg)
			}
		}
		if len(seen) == 0 {
			t.Errorf("missing ownership root %s", root)
		}
	}
	for file, forbidden := range map[string][]string{
		"http.go":                   {"mime.ParseMediaType(", "r.Header.Values(\"X-Forwarded-For\")"},
		"server.go":                 {"scheduleDebounce :=", "tEng.Store().PruneRetention", "svc.ActiveFeedTargets(", "ev.Payload.(marketdata.AllMidsPayload)", "len(kinds) > 2", "svc.ListTriggers(", "case automation.KindPrice", "ev.Type ==", "_, _ = ts.ProcessAllMids(", "_, _ = ts.ProcessTick(", "_, _ = svc.EvaluateTick("},
		"automation.go":             {"writeSSE :=", ".Store()"},
		"worldintel.go":             {"writeSSE :="},
		"marketdata.go":             {"writeSSE :="},
		"portfolio_drawdown.go":     {"eng.Store()", "DrawdownAction", "FlattenAllPaperPositions("},
		"stream_ws.go":              {"func (h *HTTPHandler) closeAllStreams(", "func (h *HTTPHandler) closeStreamsExceptSessionHash("},
		"auth.go":                   {"func pruneSessionsLocked(", "sessionCacheMu", "touchSessionIdle(", "slideLifetime", "UPDATE sessions SET expires"},
		"pair.go":                   {"INSERT INTO sessions(", "UPDATE instance SET password_salt="},
		"remote_owner.go":           {"INSERT INTO sessions(", "UPDATE instance SET password_salt="},
		"local_owner.go":            {"UPDATE instance SET password_salt="},
		"backup_v2.go":              {"os.RemoveAll(stageDir)", "tar.NewWriter(", "gzip.NewWriterLevel(", "backup.ArchiveHeader{", "backup.ScrubZeroSecretsSnapshot("},
		"wallets.go":                {"UpsertHeliusProject(", "in.SettingsProof(", "svc.FetchWalletHistory(", ".ExecutionReview(", "strings.HasSuffix(rel,"},
		"evm_wallets.go":            {"svc.ExportEVMEncryptedRecovery("},
		"step_up.go":                {"func (h *HTTPHandler) clearStepUpForSession(", "func normalizeStepUpScope(", "func NormalizeOwnerScope(", "func signerActionRequiresOwnerProof(", "func (h *HTTPHandler) webAuthnRPIDAndOrigin(", "cs.RotateOwnerPassword(", "forceRequire bool"},
		"solana_tokens.go":          {"strings.Split(rawMints"},
		"worldintel_runners.go":     {"map[*Store]"},
		"execution_stage4.go":       {"map[*Store]"},
		"tasks_http.go":             {".ActiveCount(", ".PendingApprovalID(", ".History.GetApproval(", "writeSSE :=", "taskBridges", "c.eng.Store()", "eng.Store().List", ".ListRevisions(", ".ListReflections(", "DefaultWorkflowGraphForTask(", "GetSnapshot(", "DailyLossMicroUSD("},
		"notifications_bridge.go":   {"eng.Store()", "tasks-killed:", "handleTaskNotificationEvent("},
		"../hub/proofs.go":          {"tasks.ScheduleInterval", "tasks.ValidateWorkflowGraph", "tasks.ApprovalManual"},
		"agent_tools.go":            {"eng.Store()", "fasedscript.Compile(", "len(in.Rule) > 400"},
		"agent_market_tools.go":     {"eng.Store()", "JupiterPrice", "https://lite-api.jup.ag/"},
		"workflow_host.go":          {"eng.Store()", "tasks.ParseRunRejection("},
		"trade.go":                  {"OnAlert:", "svc.RecoverPredictions(", "trade.NormalizeOrderRequest(", "sanitizeOrderToastText(", "type draftPaperTradeOrderArgs ", "toPaperOrderRequest(", `EmitEvent(ctx, "trade.fill"`},
		"../hub/deployment.go":      {"*tasks.Engine", ".Store()", "*quantlab.Service", "*desk.Service", "*marketdata.Service"},
		"../hub/export.go":          {".Store()"},
		"../telegram/workspace.go":  {"*automation.Service", "*tasks.Engine", ".Store()", "*trade.Service", "PayloadJSON", "IsApprovalTainted("},
		"../dataplugins/catalog.go": {"*marketdata.Service", "*worldintel.Service"},
		"../workflows/events.go":    {"*tasks.Engine"},
	} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, token := range forbidden {
			if strings.Contains(string(raw), token) {
				t.Errorf("%s still depends on %s", file, token)
			}
		}
	}
}

func TestAdapterBoundaryPrivateStream(t *testing.T) {
	for _, topic := range []string{"hl_user:id:", "hl_user:id: ", "lighter_user:id:other", "hl_user:bad/id", "lighter_user:"} {
		if _, err := parseStreamTopic(topic); err == nil {
			t.Errorf("accepted ambiguous private topic %q", topic)
		}
	}
	for _, topic := range []string{"hl_user:id", "lighter_user:id"} {
		if parsed, err := parseStreamTopic(topic); err != nil || parsed.raw != topic {
			t.Error("missing private stream", topic, err)
		}
	}
}
