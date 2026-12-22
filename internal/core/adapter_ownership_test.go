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
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// SubmitSignedOrder also exists on the independent Polymarket client.
		importsVenue := false
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, "\"")
			if strings.HasSuffix(path, "/hyperliquid") || strings.HasSuffix(path, "/lighter") {
				importsVenue = true
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CompositeLit:
				if sel, ok := node.Type.(*ast.SelectorExpr); ok && (sel.Sel.Name == "PolymarketApprovalRequest" || sel.Sel.Name == "PolymarketRedeemRequest") {
					t.Errorf("%s constructs signer request %s", name, sel.Sel)
				}
			case *ast.BasicLit:
				switch node.Value {
				case `"jupiter.swap"`:
					if name == "jupiter_quote.go" {
						t.Error("Core still builds swap signer request")
					}
				case `"clearinghouseState"`, `"userFills"`, `"https://api.hyperliquid.xyz/info"`:
					t.Errorf("%s still constructs a Hyperliquid info request %s", name, node.Value)
				}
			case *ast.FuncDecl:
				switch node.Name.Name {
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
				case "runNewsEventStudyForCore", "highImpactCalendarReleaseUnix", "fetchOneHeliusProjectUsage", "saveHeliusProjectsLocked", "UpsertHeliusProject":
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
					case "GetTemplate", "UpdateTask", "RunWebhook", "ActiveMacroWindow", "ActiveMacroBlackout":
						if name == "tasks_http.go" || name == "automation.go" {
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
				case "PromoteRevision", "RollbackRevision", "ClaimOrder", "ClaimTaskSignal", "RecordReflection", "ResolveOrder", "RecordPaperReview":
					t.Errorf("%s still writes task decisions %s", name, node.Sel)
				case "RecorderVenue":
					if name == "market_recorder_http.go" {
						t.Errorf("%s still resolves recording source", name)
					}
				case "AcquireFeed", "AcquireAllMids", "AcquireLiquidations", "MarkIntervalActive", "TransformCandles", "DecisionCandles":
					t.Errorf("%s still controls provider subscriptions or replay %s", name, node.Sel)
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
				case "ExecuteNativeOrders", "ExecuteAmendments", "ExecutePrediction", "BuildOrderIntent", "SubmitSwap", "ReconcileOnchainSolanaTriggers", "ReconcileVenueReceipt", "ReconcileFills", "ReconcilePrediction":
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
			if !host[owner] && (host[target] || target == "core" && owner != "core") {
				t.Errorf("reverse dependency %s -> %s", path, to)
			}
			if owner == "fillevent" || owner == "decision" || owner == "auth" {
				t.Errorf("independent contract %s imports %s", path, to)
			}
			deps[pkg] = append(deps[pkg], to)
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
	for owner, forbidden := range map[string][]string{"hub": {"agents", "trade"}, "dataplugins": {"tradeaccounts"}} {
		for _, dep := range deps[owner] {
			if slices.Contains(forbidden, dep) {
				t.Errorf("%s still imports %s directly", owner, dep)
			}
		}
	}
	// Include nested producers even if no file in the top-level package imports them.
	blocked := map[string][]string{
		"tasks":      {"trade", "workflows", "tradeexec", "tradeaccounts", "custody", "wallets", "providers", "agents"},
		"trade":      {"tasks", "workflows", "tradeexec", "tradeaccounts", "custody", "wallets", "providers", "agents"},
		"marketdata": {"trade", "tradeexec", "tradeaccounts", "tasks", "workflows", "custody", "wallets"},
		"agents":     {"providers", "tasks", "workflows", "trade", "tradeexec", "custody", "wallets"},
		"custody":    {"trade", "tradeaccounts", "tradeexec", "wallets", "tasks", "workflows"},
		"accounting": {"portfolio", "tradeexec", "tasks", "workflows"},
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
		"automation.go":             {"writeSSE :="},
		"worldintel.go":             {"writeSSE :="},
		"marketdata.go":             {"writeSSE :="},
		"portfolio_drawdown.go":     {"eng.Store()", "DrawdownAction", "FlattenAllPaperPositions("},
		"step_up.go":                {"func normalizeStepUpScope(", "func NormalizeOwnerScope("},
		"solana_tokens.go":          {"strings.Split(rawMints"},
		"worldintel_runners.go":     {"map[*Store]"},
		"execution_stage4.go":       {"map[*Store]"},
		"tasks_http.go":             {"writeSSE :=", "taskBridges", ".ListRevisions(", ".ListReflections(", "DefaultWorkflowGraphForTask(", "GetSnapshot(", "DailyLossMicroUSD("},
		"notifications_bridge.go":   {"eng.Store()"},
		"agent_tools.go":            {"eng.Store()", "fasedscript.Compile(", "len(in.Rule) > 400"},
		"agent_market_tools.go":     {"eng.Store().ListTasks(", "JupiterPrice", "https://lite-api.jup.ag/"},
		"workflow_host.go":          {"eng.Store()", "tasks.ParseRunRejection("},
		"trade.go":                  {"type draftPaperTradeOrderArgs ", "toPaperOrderRequest(", `EmitEvent(ctx, "trade.fill"`},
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
