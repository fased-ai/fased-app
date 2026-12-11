package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
	"github.com/fased-ai/fased-app/internal/httpapi"
	"github.com/fased-ai/fased-app/internal/onchain"
)

const solanaTokenAccountRentLamports uint64 = 2_039_280 // ~0.00203928 SOL per SPL / Token-2022 account

// WalletCluster groups 2..25 HD-indexed Solana wallets under one shared label, role, and batch policy.
type WalletCluster struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Role               string   `json:"role"` // trading | agent | mining | vault
	HDRootID           string   `json:"hdRootId,omitempty"`
	DerivationPathBase string   `json:"derivationPathBase"`
	WalletIDs          []string `json:"walletIds"`
	Frozen             bool     `json:"frozen"`
	MaxPerTxSol        string   `json:"maxPerTxSol,omitempty"`
	MaxDailySol        string   `json:"maxDailySol,omitempty"`
	ApprovalMode       string   `json:"approvalMode,omitempty"`
	CreatedAt          int64    `json:"createdAt"`
	UpdatedAt          int64    `json:"updatedAt"`
}

type CreateWalletClusterRequest struct {
	Name         string `json:"name"`
	Count        int    `json:"count"` // 2..25
	Role         string `json:"role"`  // trading | agent | mining | vault
	RPCURL       string `json:"rpcUrl,omitempty"`
	MaxPerTxSol  string `json:"maxPerTxSol,omitempty"`
	MaxDailySol  string `json:"maxDailySol,omitempty"`
	ApprovalMode string `json:"approvalMode,omitempty"`
}

type BatchDisperseRequest struct {
	SourceWalletID   string            `json:"sourceWalletId"`
	ClusterID        string            `json:"clusterId,omitempty"`
	TargetWalletIDs  []string          `json:"targetWalletIds,omitempty"`
	Mode             string            `json:"mode"` // equal | custom | smart_top_up
	TotalSol         string            `json:"totalSol,omitempty"`
	TargetBalanceSol string            `json:"targetBalanceSol,omitempty"`
	CustomAmountsSol map[string]string `json:"customAmountsSol,omitempty"`
	DryRun           bool              `json:"dryRun"`
}

type BatchTransferItem struct {
	WalletID       string `json:"walletId"`
	WalletName     string `json:"walletName"`
	Address        string `json:"address"`
	CurrentSol     string `json:"currentSol,omitempty"`
	AmountLamports string `json:"amountLamports"`
	AmountSol      string `json:"amountSol"`
	Status         string `json:"status"` // planned | executed | skipped | failed
	TxSignature    string `json:"txSignature,omitempty"`
	Message        string `json:"message,omitempty"`
}

type BatchDisperseResponse struct {
	DryRun            bool                `json:"dryRun"`
	Mode              string              `json:"mode"`
	SourceWalletID    string              `json:"sourceWalletId"`
	SourceBalanceSol  string              `json:"sourceBalanceSol"`
	TotalLamports     string              `json:"totalLamports"`
	TotalSol          string              `json:"totalSol"`
	SufficientBalance bool                `json:"sufficientBalance"`
	ExecutedCount     int                 `json:"executedCount"`
	Items             []BatchTransferItem `json:"items"`
}

type BatchConsolidateRequest struct {
	ClusterID        string   `json:"clusterId,omitempty"`
	SourceWalletIDs  []string `json:"sourceWalletIds,omitempty"`
	DestinationVault string   `json:"destinationVault"` // @wallet:<id> or Solana Base58 address
	KeepReserveSol   string   `json:"keepReserveSol,omitempty"`
	IncludeTokens    bool     `json:"includeTokens,omitempty"`
	TokenMint        string   `json:"tokenMint,omitempty"` // optional single mint filter when IncludeTokens=true
	DryRun           bool     `json:"dryRun"`
}

type BatchConsolidateResponse struct {
	DryRun             bool                `json:"dryRun"`
	DestinationAddress string              `json:"destinationAddress"`
	TotalLamports      string              `json:"totalLamports"`
	TotalSol           string              `json:"totalSol"`
	TokensConsolidated int                 `json:"tokensConsolidated,omitempty"`
	ExecutedCount      int                 `json:"executedCount"`
	Items              []BatchTransferItem `json:"items"`
}

type RentReclaimRequest struct {
	ClusterID        string   `json:"clusterId,omitempty"`
	WalletIDs        []string `json:"walletIds,omitempty"`
	IncludeDust      bool     `json:"includeDust,omitempty"`
	ConfirmBurnMints []string `json:"confirmBurnMints,omitempty"`
	DestinationVault string   `json:"destinationVault,omitempty"`
	Execute          bool     `json:"execute,omitempty"`
}

type RentReclaimAccountItem struct {
	WalletID     string `json:"walletId"`
	WalletName   string `json:"walletName"`
	Mint         string `json:"mint"`
	Symbol       string `json:"symbol"`
	TokenProgram string `json:"tokenProgram"`
	BalanceHuman string `json:"balanceHuman"`
	Kind         string `json:"kind"` // empty_ata | dust_token
	RentLamports string `json:"rentLamports"`
	RentSol      string `json:"rentSol"`
	Status       string `json:"status,omitempty"` // planned | executed | skipped | failed
	TxSignature  string `json:"txSignature,omitempty"`
	Message      string `json:"message,omitempty"`
}

type RentReclaimResponse struct {
	Executed            bool                     `json:"executed"`
	ScannedWallets      int                      `json:"scannedWallets"`
	ReclaimableAccounts int                      `json:"reclaimableAccounts"`
	ClosedCount         int                      `json:"closedCount"`
	TotalRentLamports   string                   `json:"totalRentLamports"`
	TotalRentSol        string                   `json:"totalRentSol"`
	DestinationAddress  string                   `json:"destinationAddress,omitempty"`
	Items               []RentReclaimAccountItem `json:"items"`
}

var walletClustersMu sync.Mutex

func (s *Store) walletClustersPath() string {
	return filepath.Join(s.dir, "wallet-clusters.json")
}

func (s *Store) loadWalletClustersLocked() ([]WalletCluster, error) {
	raw, err := os.ReadFile(s.walletClustersPath())
	if errors.Is(err, os.ErrNotExist) {
		return []WalletCluster{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []WalletCluster
	if err := json.Unmarshal(raw, &list); err != nil {
		return []WalletCluster{}, nil
	}
	if list == nil {
		list = []WalletCluster{}
	}
	return list, nil
}

func (s *Store) saveWalletClustersLocked(list []WalletCluster) error {
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.walletClustersPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.walletClustersPath())
}

func (s *Store) ListWalletClusters(_ context.Context) ([]WalletCluster, error) {
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	return s.loadWalletClustersLocked()
}

func (s *Store) CreateWalletCluster(ctx context.Context, req CreateWalletClusterRequest) (WalletCluster, []custody.WalletPublic, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 48 {
		return WalletCluster{}, nil, errors.New("cluster name must be 1..48 characters")
	}
	if req.Count < 2 || req.Count > 25 {
		return WalletCluster{}, nil, errors.New("cluster count must be between 2 and 25 wallets")
	}
	role := strings.ToLower(strings.TrimSpace(req.Role))
	switch role {
	case custody.RoleTrading, custody.RoleAgent, custody.RoleMining, custody.RoleVault:
	default:
		role = custody.RoleTrading
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return WalletCluster{}, nil, errors.New("custody signer unavailable")
	}

	var perTxLamports, dailyLamports uint64
	if strings.TrimSpace(req.MaxPerTxSol) != "" {
		v, pErr := custody.ParseHumanSOLToLamports(req.MaxPerTxSol)
		if pErr != nil {
			return WalletCluster{}, nil, fmt.Errorf("invalid maxPerTxSol: %w", pErr)
		}
		perTxLamports = v
	}
	if strings.TrimSpace(req.MaxDailySol) != "" {
		v, pErr := custody.ParseHumanSOLToLamports(req.MaxDailySol)
		if pErr != nil {
			return WalletCluster{}, nil, fmt.Errorf("invalid maxDailySol: %w", pErr)
		}
		dailyLamports = v
	}

	var tmpl []custody.ClusterPolicyTemplate
	if perTxLamports > 0 || dailyLamports > 0 || strings.TrimSpace(req.ApprovalMode) != "" {
		tmpl = []custody.ClusterPolicyTemplate{{
			MaxPerTxLamports: perTxLamports,
			MaxDailyLamports: dailyLamports,
			ApprovalMode:     strings.TrimSpace(req.ApprovalMode),
		}}
	}
	rootID, derivedWallets, cErr := svc.CreateNativeWalletCluster(ctx, name, req.Count, role, strings.TrimSpace(req.RPCURL), tmpl...)
	if cErr != nil {
		return WalletCluster{}, nil, fmt.Errorf("create HD wallet cluster: %w", cErr)
	}
	created := make([]custody.WalletPublic, 0, len(derivedWallets))
	walletIDs := make([]string, 0, len(derivedWallets))
	for _, w := range derivedWallets {
		created = append(created, w)
		walletIDs = append(walletIDs, w.ID)
	}

	var b [6]byte
	_, _ = rand.Read(b[:])
	now := time.Now().UTC().Unix()
	cluster := WalletCluster{
		ID:                 "clu_" + hex.EncodeToString(b[:]),
		Name:               name,
		Role:               role,
		HDRootID:           rootID,
		DerivationPathBase: "m/44'/501'/i'/0'",
		WalletIDs:          walletIDs,
		Frozen:             false,
		MaxPerTxSol:        strings.TrimSpace(req.MaxPerTxSol),
		MaxDailySol:        strings.TrimSpace(req.MaxDailySol),
		ApprovalMode:       strings.TrimSpace(req.ApprovalMode),
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err := s.loadWalletClustersLocked()
	if err != nil {
		return WalletCluster{}, created, err
	}
	list = append(list, cluster)
	if err := s.saveWalletClustersLocked(list); err != nil {
		return WalletCluster{}, created, err
	}
	return cluster, created, nil
}

// DeriveNextWalletInCluster derives the next SLIP-0010 child wallet from the cluster's
// sealed hd_roots seed inside fased-signer and appends it to the cluster's WalletIDs.
func (s *Store) DeriveNextWalletInCluster(ctx context.Context, clusterID, name, rpcURL string) (WalletCluster, custody.WalletPublic, error) {
	cleanID := strings.TrimSpace(clusterID)
	walletClustersMu.Lock()
	list, err := s.loadWalletClustersLocked()
	walletClustersMu.Unlock()
	if err != nil {
		return WalletCluster{}, custody.WalletPublic{}, err
	}
	var target *WalletCluster
	for i := range list {
		if list[i].ID == cleanID {
			cp := list[i]
			target = &cp
			break
		}
	}
	if target == nil {
		return WalletCluster{}, custody.WalletPublic{}, errors.New("wallet cluster not found")
	}
	if strings.TrimSpace(target.HDRootID) == "" {
		return WalletCluster{}, custody.WalletPublic{}, errors.New("wallet cluster has no HD root seed")
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return WalletCluster{}, custody.WalletPublic{}, errors.New("custody signer unavailable")
	}

	var tmpl []custody.ClusterPolicyTemplate
	var perTxLamports, dailyLamports uint64
	if strings.TrimSpace(target.MaxPerTxSol) != "" {
		if v, pErr := custody.ParseHumanSOLToLamports(target.MaxPerTxSol); pErr == nil {
			perTxLamports = v
		}
	}
	if strings.TrimSpace(target.MaxDailySol) != "" {
		if v, pErr := custody.ParseHumanSOLToLamports(target.MaxDailySol); pErr == nil {
			dailyLamports = v
		}
	}
	if perTxLamports > 0 || dailyLamports > 0 || strings.TrimSpace(target.ApprovalMode) != "" {
		tmpl = []custody.ClusterPolicyTemplate{{
			MaxPerTxLamports: perTxLamports,
			MaxDailyLamports: dailyLamports,
			ApprovalMode:     strings.TrimSpace(target.ApprovalMode),
		}}
	}
	derived, err := svc.DeriveNextClusterWallet(ctx, target.HDRootID, strings.TrimSpace(name), target.Role, strings.TrimSpace(rpcURL), tmpl...)
	if err != nil {
		return WalletCluster{}, custody.WalletPublic{}, err
	}

	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err = s.loadWalletClustersLocked()
	if err != nil {
		return *target, derived, err
	}
	for i := range list {
		if list[i].ID == cleanID {
			list[i].WalletIDs = append(list[i].WalletIDs, derived.ID)
			list[i].UpdatedAt = time.Now().UTC().Unix()
			if err := s.saveWalletClustersLocked(list); err != nil {
				return list[i], derived, err
			}
			return list[i], derived, nil
		}
	}
	return *target, derived, nil
}

// ExportWalletClusterHDRootRecovery exports an Argon2id+AES-256-GCM encrypted backup of the cluster's HD root seed.
func (s *Store) ExportWalletClusterHDRootRecovery(ctx context.Context, clusterID, passphrase string) ([]byte, string, error) {
	cleanID := strings.TrimSpace(clusterID)
	walletClustersMu.Lock()
	list, err := s.loadWalletClustersLocked()
	walletClustersMu.Unlock()
	if err != nil {
		return nil, "", err
	}
	var hdRootID string
	for _, c := range list {
		if c.ID == cleanID || c.HDRootID == cleanID {
			hdRootID = c.HDRootID
			break
		}
	}
	if strings.TrimSpace(hdRootID) == "" {
		return nil, "", errors.New("wallet cluster or HD root not found")
	}
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return nil, "", errors.New("custody signer unavailable")
	}
	return svc.ExportEncryptedHDRootRecovery(ctx, hdRootID, passphrase, "owner")
}

// ImportWalletClusterHDRootRecovery imports an Argon2id+AES-256-GCM HD root recovery package and registers a WalletCluster.
func (s *Store) ImportWalletClusterHDRootRecovery(ctx context.Context, archiveRaw []byte, passphrase, name string, count int, role, rpcURL string) (WalletCluster, []custody.WalletPublic, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return WalletCluster{}, nil, errors.New("custody signer unavailable")
	}
	rootID, derivedWallets, err := svc.ImportEncryptedHDRootRecovery(ctx, archiveRaw, passphrase, strings.TrimSpace(name), count, strings.TrimSpace(role), strings.TrimSpace(rpcURL))
	if err != nil {
		return WalletCluster{}, nil, err
	}
	walletIDs := make([]string, 0, len(derivedWallets))
	effRole := strings.ToLower(strings.TrimSpace(role))
	for _, w := range derivedWallets {
		walletIDs = append(walletIDs, w.ID)
		if effRole == "" {
			effRole = w.Role
		}
	}
	if effRole == "" {
		effRole = custody.RoleTrading
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "Restored Cluster"
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	now := time.Now().UTC().Unix()
	cluster := WalletCluster{
		ID:                 "clu_" + hex.EncodeToString(b[:]),
		Name:               cleanName,
		Role:               effRole,
		HDRootID:           rootID,
		DerivationPathBase: "m/44'/501'/i'/0'",
		WalletIDs:          walletIDs,
		Frozen:             false,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err := s.loadWalletClustersLocked()
	if err != nil {
		return cluster, derivedWallets, err
	}
	list = append(list, cluster)
	if err := s.saveWalletClustersLocked(list); err != nil {
		return cluster, derivedWallets, err
	}
	return cluster, derivedWallets, nil
}

func (s *Store) SetWalletClusterFreeze(ctx context.Context, clusterID string, frozen bool, reason string) (WalletCluster, int, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return WalletCluster{}, 0, errors.New("custody signer unavailable")
	}
	clean := strings.TrimSpace(clusterID)
	walletClustersMu.Lock()
	list, err := s.loadWalletClustersLocked()
	walletClustersMu.Unlock()
	if err != nil {
		return WalletCluster{}, 0, err
	}
	idx := -1
	for i := range list {
		if list[i].ID == clean {
			idx = i
			break
		}
	}
	if idx < 0 {
		return WalletCluster{}, 0, errors.New("wallet cluster not found")
	}

	updated := 0
	var firstErr error
	for _, wid := range list[idx].WalletIDs {
		if _, fErr := svc.SetFreeze(ctx, wid, frozen, nonEmpty(strings.TrimSpace(reason), "Cluster freeze"), "owner-cluster"); fErr != nil {
			if firstErr == nil {
				firstErr = fErr
			}
		} else {
			updated++
		}
	}
	if len(list[idx].WalletIDs) > 0 && firstErr != nil {
		return list[idx], updated, fmt.Errorf("cluster freeze update failed (%d/%d wallets updated): %w", updated, len(list[idx].WalletIDs), firstErr)
	}

	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err = s.loadWalletClustersLocked()
	if err != nil {
		return WalletCluster{}, updated, err
	}
	for i := range list {
		if list[i].ID == clean {
			list[i].Frozen = frozen
			list[i].UpdatedAt = time.Now().UTC().Unix()
			_ = s.saveWalletClustersLocked(list)
			return list[i], updated, nil
		}
	}
	return WalletCluster{}, updated, errors.New("wallet cluster not found")
}

func (s *Store) RenameWalletCluster(_ context.Context, clusterID, name string) (WalletCluster, error) {
	cleanID := strings.TrimSpace(clusterID)
	cleanName := strings.TrimSpace(name)
	if cleanID == "" {
		return WalletCluster{}, errors.New("cluster id is required")
	}
	if rc := len([]rune(cleanName)); rc < 1 || rc > 64 {
		return WalletCluster{}, errors.New("cluster name must be 1..64 characters")
	}
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err := s.loadWalletClustersLocked()
	if err != nil {
		return WalletCluster{}, err
	}
	for i := range list {
		if list[i].ID == cleanID {
			list[i].Name = cleanName
			list[i].UpdatedAt = time.Now().UTC().Unix()
			if err := s.saveWalletClustersLocked(list); err != nil {
				return WalletCluster{}, err
			}
			return list[i], nil
		}
	}
	return WalletCluster{}, errors.New("wallet cluster not found")
}

func (s *Store) DeleteWalletCluster(_ context.Context, clusterID string) error {
	clean := strings.TrimSpace(clusterID)
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	list, err := s.loadWalletClustersLocked()
	if err != nil {
		return err
	}
	next := make([]WalletCluster, 0, len(list))
	found := false
	for _, c := range list {
		if c.ID == clean {
			found = true
			continue
		}
		next = append(next, c)
	}
	if !found {
		return errors.New("wallet cluster not found")
	}
	return s.saveWalletClustersLocked(next)
}

func (s *Store) resolveTargetWallets(ctx context.Context, clusterID string, explicitIDs []string, allWallets []custody.WalletPublic) ([]custody.WalletPublic, error) {
	wanted := map[string]bool{}
	if strings.TrimSpace(clusterID) != "" {
		clusters, err := s.ListWalletClusters(ctx)
		if err != nil {
			return nil, err
		}
		found := false
		for _, c := range clusters {
			if c.ID == strings.TrimSpace(clusterID) {
				found = true
				for _, wid := range c.WalletIDs {
					wanted[wid] = true
				}
				break
			}
		}
		if !found {
			return nil, errors.New("wallet cluster not found")
		}
	}
	for _, id := range explicitIDs {
		if t := strings.TrimSpace(id); t != "" {
			wanted[t] = true
		}
	}
	out := make([]custody.WalletPublic, 0, len(allWallets))
	implicitAll := strings.TrimSpace(clusterID) == "" && len(explicitIDs) == 0
	for _, w := range allWallets {
		if implicitAll {
			if w.Role == custody.RoleVault {
				continue
			}
			out = append(out, w)
			continue
		}
		if wanted[w.ID] {
			out = append(out, w)
		}
	}
	return out, nil
}

// waitCustodyLedgerTerminal reconciles a broadcast ledger entry until it reaches a terminal state
// (confirmed or failed) or times out, preventing sequential multi-tx loops on the same wallet from
// tripping ErrAmbiguousState on live RPC. Returns immediately when already confirmed/failed (e.g. fixtures).
func waitCustodyLedgerTerminal(ctx context.Context, svc custody.Backend, walletID string, entry custody.LedgerEntry, maxWait time.Duration) custody.LedgerEntry {
	if entry.ID == "" || entry.State == custody.LedgerConfirmed || entry.State == custody.LedgerFailed {
		return entry
	}
	if maxWait <= 0 {
		maxWait = 20 * time.Second
	}
	deadline := time.Now().Add(maxWait)
	cur := entry
	delays := []time.Duration{1 * time.Second, 1500 * time.Millisecond, 2500 * time.Millisecond, 3 * time.Second}
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		if ctx.Err() != nil {
			return cur
		}
		if rec, err := svc.ReconcileLedgerEntry(ctx, walletID, cur.ID); err == nil {
			cur = rec
			if cur.State == custody.LedgerConfirmed || cur.State == custody.LedgerFailed {
				return cur
			}
		}
		wait := delays[min(attempt, len(delays)-1)]
		select {
		case <-ctx.Done():
			return cur
		case <-time.After(wait):
		}
	}
	return cur
}

func (s *Store) RunBatchDisperse(ctx context.Context, req BatchDisperseRequest) (BatchDisperseResponse, error) {
	_, _, execFn, immediate, err := s.prepareBatchDisperse(ctx, req)
	if err != nil {
		return BatchDisperseResponse{}, err
	}
	if execFn == nil {
		return immediate, nil
	}
	res, err := execFn(ctx)
	if err != nil {
		return BatchDisperseResponse{}, err
	}
	return res.(BatchDisperseResponse), nil
}

func (s *Store) prepareBatchDisperse(ctx context.Context, req BatchDisperseRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), BatchDisperseResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := svc.ListWallets(ctx)
	if err != nil {
		return "", nil, nil, BatchDisperseResponse{}, err
	}
	var src *custody.WalletPublic
	for i := range allWallets {
		if allWallets[i].ID == strings.TrimSpace(req.SourceWalletID) {
			src = &allWallets[i]
			break
		}
	}
	if src == nil {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("sourceWalletId not found")
	}
	if src.Custody != custody.CustodyNativeSigner {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("batch disperse requires a native signer source wallet")
	}
	if !req.DryRun {
		if s.isGlobalKillActive(ctx) {
			return "", nil, nil, BatchDisperseResponse{}, errGlobalKillSwitchActive
		}
		if err := s.checkMainnetCustodyAllowed(ctx, svc, src.ID); err != nil {
			return "", nil, nil, BatchDisperseResponse{}, err
		}
	}

	targets, err := s.resolveTargetWallets(ctx, req.ClusterID, req.TargetWalletIDs, allWallets)
	if err != nil {
		return "", nil, nil, BatchDisperseResponse{}, err
	}
	filteredTargets := make([]custody.WalletPublic, 0, len(targets))
	for _, w := range targets {
		if w.ID != src.ID && w.PublicKey != src.PublicKey {
			filteredTargets = append(filteredTargets, w)
		}
	}
	if len(filteredTargets) == 0 {
		return "", nil, nil, BatchDisperseResponse{}, errors.New("at least one target wallet distinct from source is required")
	}

	srcBal, err := svc.FetchBalance(ctx, src.ID)
	if err != nil {
		return "", nil, nil, BatchDisperseResponse{}, fmt.Errorf("fetch source balance: %w", err)
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "equal", "custom", "smart_top_up":
	default:
		mode = "equal"
	}

	var equalEach uint64
	if mode == "equal" {
		totalLam, pErr := custody.ParseHumanSOLToLamports(req.TotalSol)
		if pErr != nil || totalLam == 0 {
			return "", nil, nil, BatchDisperseResponse{}, errors.New("valid positive totalSol required for equal mode")
		}
		equalEach = totalLam / uint64(len(filteredTargets))
		if equalEach == 0 {
			return "", nil, nil, BatchDisperseResponse{}, errors.New("totalSol is too small to split across targets")
		}
	}

	var targetBalLam uint64
	if mode == "smart_top_up" {
		tLam, pErr := custody.ParseHumanSOLToLamports(req.TargetBalanceSol)
		if pErr != nil || tLam == 0 {
			return "", nil, nil, BatchDisperseResponse{}, errors.New("valid positive targetBalanceSol required for smart_top_up mode")
		}
		targetBalLam = tLam
	}

	out := BatchDisperseResponse{
		DryRun:           req.DryRun,
		Mode:             mode,
		SourceWalletID:   src.ID,
		SourceBalanceSol: custody.FormatLamportsToSOL(srcBal.Lamports),
		Items:            make([]BatchTransferItem, 0, len(filteredTargets)),
	}

	// Pre-batch SOL balances for smart_top_up targets using 1-credit getMultipleAccounts (ReadWalletAccountsRPC)
	// instead of N × 10-credit Helius DAS FetchBalance calls!
	targetLamports := make(map[string]uint64, len(filteredTargets))
	targetLamportsOK := make(map[string]bool, len(filteredTargets))
	if mode == "smart_top_up" && len(filteredTargets) > 0 {
		for off := 0; off < len(filteredTargets); off += 100 {
			end := min(off+100, len(filteredTargets))
			chunk := filteredTargets[off:end]
			addrs := make([]string, len(chunk))
			for i, tw := range chunk {
				addrs[i] = tw.PublicKey
			}
			if res, rErr := svc.ReadWalletAccountsRPC(ctx, src.ID, addrs); rErr == nil && len(res.Lamports) == len(chunk) {
				// Fixture mode returns empty 0 lamports for ReadWalletAccountsRPC; only trust live RPC lamports when non-fixture.
				if !(s.providerFixture && s.marketDataTransport == nil) {
					for i, tw := range chunk {
						targetLamports[tw.ID] = res.Lamports[i]
						targetLamportsOK[tw.ID] = true
					}
				}
			}
		}
	}

	type pendingLeg struct {
		itemIdx int
		dest    string
		amount  uint64
	}
	var totalNeeded uint64
	pending := make([]pendingLeg, 0, len(filteredTargets))
	for _, tw := range filteredTargets {
		var amt uint64
		curStr := ""
		switch mode {
		case "equal":
			amt = equalEach
		case "custom":
			rawAmt := strings.TrimSpace(req.CustomAmountsSol[tw.ID])
			if rawAmt == "" {
				rawAmt = strings.TrimSpace(req.CustomAmountsSol[tw.PublicKey])
			}
			if rawAmt != "" {
				v, pErr := custody.ParseHumanSOLToLamports(rawAmt)
				if pErr != nil {
					return "", nil, nil, BatchDisperseResponse{}, fmt.Errorf("invalid custom amount for %s: %w", tw.Name, pErr)
				}
				amt = v
			}
		case "smart_top_up":
			if targetLamportsOK[tw.ID] {
				lamps := targetLamports[tw.ID]
				curStr = custody.FormatLamportsToSOL(lamps)
				if lamps < targetBalLam {
					amt = targetBalLam - lamps
				}
			} else {
				tb, bErr := svc.FetchBalance(ctx, tw.ID)
				if bErr != nil {
					out.Items = append(out.Items, BatchTransferItem{
						WalletID:       tw.ID,
						WalletName:     tw.Name,
						Address:        tw.PublicKey,
						AmountLamports: "0",
						AmountSol:      "0",
						Status:         "failed",
						Message:        "Could not read balance: " + bErr.Error(),
					})
					continue
				}
				curStr = custody.FormatLamportsToSOL(tb.Lamports)
				if tb.Lamports < targetBalLam {
					amt = targetBalLam - tb.Lamports
				}
			}
		}

		item := BatchTransferItem{
			WalletID:       tw.ID,
			WalletName:     tw.Name,
			Address:        tw.PublicKey,
			CurrentSol:     curStr,
			AmountLamports: fmt.Sprintf("%d", amt),
			AmountSol:      custody.FormatLamportsToSOL(amt),
		}
		if amt == 0 {
			item.Status = "skipped"
			item.Message = "Already at or above target balance"
			out.Items = append(out.Items, item)
			continue
		}
		totalNeeded += amt
		item.Status = "planned"
		item.Message = fmt.Sprintf("Ready to send %s SOL", item.AmountSol)
		idx := len(out.Items)
		out.Items = append(out.Items, item)
		pending = append(pending, pendingLeg{itemIdx: idx, dest: tw.PublicKey, amount: amt})
	}

	const gasReserve uint64 = 2_000_000
	out.TotalLamports = fmt.Sprintf("%d", totalNeeded)
	out.TotalSol = custody.FormatLamportsToSOL(totalNeeded)
	out.SufficientBalance = srcBal.Lamports >= totalNeeded+gasReserve

	if req.DryRun || len(pending) == 0 {
		return "batch-disperse", nil, nil, out, nil
	}

	type preparedDisperseChunk struct {
		chunk []pendingLeg
		rev   custody.WalletReview
	}
	preparedChunks := make([]preparedDisperseChunk, 0, (len(pending)+15)/16)
	manifestItems := make([]custody.BatchManifestItem, 0, (len(pending)+15)/16)

	// Pack up to 16 recipients per atomic Solana batch transaction so live RPC never stalls
	// with ErrAmbiguousState and priority fees are amortized across the cluster.
	const maxBatchLegs = 16
	for start := 0; start < len(pending); start += maxBatchLegs {
		end := start + maxBatchLegs
		if end > len(pending) {
			end = len(pending)
		}
		chunk := pending[start:end]
		var (
			rev  custody.WalletReview
			rErr error
		)
		if len(chunk) == 1 {
			rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:    src.ID,
				Operation:   "solana.nativeTransfer",
				Destination: chunk[0].dest,
				AmountRaw:   chunk[0].amount,
			})
		} else {
			legs := make([]custody.BatchTransferInput, 0, len(chunk))
			for _, pl := range chunk {
				legs = append(legs, custody.BatchTransferInput{
					Destination: pl.dest,
					AmountRaw:   pl.amount,
				})
			}
			rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:       src.ID,
				Operation:      "solana.batchNativeTransfer",
				BatchTransfers: legs,
			})
		}
		if rErr != nil {
			for _, pl := range chunk {
				out.Items[pl.itemIdx].Status = "failed"
				out.Items[pl.itemIdx].Message = rErr.Error()
			}
			continue
		}
		if !rev.SimulationOK {
			msg := nonEmpty(rev.SimulationError, "simulation failed")
			for _, pl := range chunk {
				out.Items[pl.itemIdx].Status = "failed"
				out.Items[pl.itemIdx].Message = msg
			}
			continue
		}
		preparedChunks = append(preparedChunks, preparedDisperseChunk{chunk: chunk, rev: rev})
		manifestItems = append(manifestItems, custody.BatchManifestItem{
			WalletID:  src.ID,
			ReviewID:  rev.ID,
			Operation: rev.Operation,
			TxDigest:  rev.TxDigest,
		})
	}
	if len(preparedChunks) == 0 {
		return "batch-disperse", nil, nil, out, nil
	}
	srcID := src.ID
	execFn := func(execCtx context.Context) (any, error) {
		for idx, pc := range preparedChunks {
			led, eErr := svc.ExecuteNativeReview(execCtx, srcID, pc.rev.ID, "batch-disperse")
			if eErr != nil {
				for _, pl := range pc.chunk {
					out.Items[pl.itemIdx].Status = "failed"
					out.Items[pl.itemIdx].Message = eErr.Error()
				}
				continue
			}
			sig := nonEmpty(led.TxSignature, pc.rev.ID)
			for _, pl := range pc.chunk {
				out.Items[pl.itemIdx].Status = "executed"
				out.Items[pl.itemIdx].TxSignature = sig
				out.ExecutedCount++
			}
			if idx+1 < len(preparedChunks) {
				waitCustodyLedgerTerminal(execCtx, svc, srcID, led, 20*time.Second)
			}
		}
		return out, nil
	}
	return "batch-disperse", manifestItems, execFn, out, nil
}

func (s *Store) RunBatchConsolidate(ctx context.Context, req BatchConsolidateRequest) (BatchConsolidateResponse, error) {
	_, _, execFn, immediate, err := s.prepareBatchConsolidate(ctx, req)
	if err != nil {
		return BatchConsolidateResponse{}, err
	}
	if execFn == nil {
		return immediate, nil
	}
	res, err := execFn(ctx)
	if err != nil {
		return BatchConsolidateResponse{}, err
	}
	return res.(BatchConsolidateResponse), nil
}

func (s *Store) prepareBatchConsolidate(ctx context.Context, req BatchConsolidateRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), BatchConsolidateResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return "", nil, nil, BatchConsolidateResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := svc.ListWallets(ctx)
	if err != nil {
		return "", nil, nil, BatchConsolidateResponse{}, err
	}
	rawDest := strings.TrimSpace(req.DestinationVault)
	destAddr := ""
	destID := ""
	if strings.HasPrefix(rawDest, "@wallet:") {
		tid := strings.TrimPrefix(rawDest, "@wallet:")
		for _, w := range allWallets {
			if w.ID == tid {
				destAddr = w.PublicKey
				destID = w.ID
				break
			}
		}
		if destAddr == "" {
			return "", nil, nil, BatchConsolidateResponse{}, errors.New("destination vault wallet not found")
		}
	} else {
		clean, _, vErr := custody.ValidateSolanaPublicAddress(rawDest)
		if vErr != nil {
			return "", nil, nil, BatchConsolidateResponse{}, errors.New("destinationVault must be @wallet:<id> or Solana Base58 address")
		}
		destAddr = clean
	}

	reserve := uint64(5_000_000) // default keep 0.005 SOL
	if strings.TrimSpace(req.KeepReserveSol) != "" {
		v, pErr := custody.ParseHumanSOLToLamports(req.KeepReserveSol)
		if pErr != nil {
			return "", nil, nil, BatchConsolidateResponse{}, fmt.Errorf("invalid keepReserveSol: %w", pErr)
		}
		reserve = v
	}

	sources, err := s.resolveTargetWallets(ctx, req.ClusterID, req.SourceWalletIDs, allWallets)
	if err != nil {
		return "", nil, nil, BatchConsolidateResponse{}, err
	}
	if !req.DryRun {
		if s.isGlobalKillActive(ctx) {
			return "", nil, nil, BatchConsolidateResponse{}, errGlobalKillSwitchActive
		}
		for _, w := range sources {
			if w.Custody != custody.CustodyNativeSigner || w.ID == destID || w.PublicKey == destAddr {
				continue
			}
			if err := s.checkMainnetCustodyAllowed(ctx, svc, w.ID); err != nil {
				return "", nil, nil, BatchConsolidateResponse{}, err
			}
		}
	}

	out := BatchConsolidateResponse{
		DryRun:             req.DryRun,
		DestinationAddress: destAddr,
		Items:              make([]BatchTransferItem, 0, len(sources)),
	}
	type preparedTokenSweep struct {
		label string
		rev   custody.WalletReview
	}
	type preparedWalletConsolidate struct {
		itemIdx     int
		walletID    string
		tokenSweeps []preparedTokenSweep
		solRev      *custody.WalletReview
		prepErrs    []string
	}
	preparedWallets := make([]preparedWalletConsolidate, 0, len(sources))
	manifestItems := make([]custody.BatchManifestItem, 0, len(sources))
	var totalLam uint64
	for _, w := range sources {
		if w.Custody != custody.CustodyNativeSigner || w.ID == destID || w.PublicKey == destAddr {
			continue
		}
		bal, bErr := svc.FetchBalance(ctx, w.ID)
		if bErr != nil {
			out.Items = append(out.Items, BatchTransferItem{
				WalletID:   w.ID,
				WalletName: w.Name,
				Address:    w.PublicKey,
				Status:     "skipped",
				Message:    bErr.Error(),
			})
			continue
		}
		var sweep uint64
		if bal.Lamports > reserve {
			sweep = bal.Lamports - reserve
		}
		var tokensToSweep []custody.TokenBalance
		if req.IncludeTokens || strings.TrimSpace(req.TokenMint) != "" {
			filterMint := strings.TrimSpace(req.TokenMint)
			for _, tok := range bal.Tokens {
				if tok.AmountRaw == 0 {
					continue
				}
				if filterMint != "" && tok.Mint != filterMint {
					continue
				}
				tokensToSweep = append(tokensToSweep, tok)
			}
		}
		item := BatchTransferItem{
			WalletID:       w.ID,
			WalletName:     w.Name,
			Address:        w.PublicKey,
			CurrentSol:     custody.FormatLamportsToSOL(bal.Lamports),
			AmountLamports: fmt.Sprintf("%d", sweep),
			AmountSol:      custody.FormatLamportsToSOL(sweep),
		}
		if sweep == 0 && len(tokensToSweep) == 0 {
			item.Status = "skipped"
			item.Message = "Balance at or below reserve"
			out.Items = append(out.Items, item)
			continue
		}
		totalLam += sweep
		if req.DryRun {
			item.Status = "planned"
			if len(tokensToSweep) > 0 {
				item.Message = fmt.Sprintf("Ready to consolidate %s SOL + %d token(s)", item.AmountSol, len(tokensToSweep))
			} else {
				item.Message = fmt.Sprintf("Ready to consolidate %s SOL", item.AmountSol)
			}
			out.Items = append(out.Items, item)
			continue
		}
		itemIdx := len(out.Items)
		out.Items = append(out.Items, item)
		pw := preparedWalletConsolidate{
			itemIdx:  itemIdx,
			walletID: w.ID,
		}
		// 1. Prepare SPL/Token-2022 consolidation reviews up front so the batch manifest covers every leg.
		for _, tok := range tokensToSweep {
			label := nonEmpty(tok.Symbol, tok.Mint[:min(6, len(tok.Mint))])
			tRev, trErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:      w.ID,
				Operation:     "solana.splTransferChecked",
				Destination:   destAddr,
				Mint:          tok.Mint,
				TokenProgram:  tok.TokenProgram,
				Decimals:      tok.Decimals,
				AmountRaw:     tok.AmountRaw,
				CreateDestATA: true,
			})
			if trErr != nil {
				pw.prepErrs = append(pw.prepErrs, fmt.Sprintf("%s: %v", label, trErr))
				continue
			}
			if !tRev.SimulationOK {
				pw.prepErrs = append(pw.prepErrs, fmt.Sprintf("%s: %s", label, nonEmpty(tRev.SimulationError, "simulation failed")))
				continue
			}
			pw.tokenSweeps = append(pw.tokenSweeps, preparedTokenSweep{label: label, rev: tRev})
			manifestItems = append(manifestItems, custody.BatchManifestItem{
				WalletID:  w.ID,
				ReviewID:  tRev.ID,
				Operation: tRev.Operation,
				TxDigest:  tRev.TxDigest,
			})
		}
		// 2. Reserve conservative ATA rent+fee headroom for prepared token sweeps before preparing SOL consolidation.
		solSweep := sweep
		if len(pw.tokenSweeps) > 0 {
			const perTokenFeeAndRent uint64 = 2_054_280
			overhead := uint64(len(pw.tokenSweeps)) * perTokenFeeAndRent
			if solSweep > overhead {
				solSweep -= overhead
			} else {
				solSweep = 0
			}
			out.Items[itemIdx].AmountLamports = fmt.Sprintf("%d", solSweep)
			out.Items[itemIdx].AmountSol = custody.FormatLamportsToSOL(solSweep)
		}
		if solSweep > 0 {
			rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
				WalletID:    w.ID,
				Operation:   "solana.nativeTransfer",
				Destination: destAddr,
				AmountRaw:   solSweep,
			})
			if rErr != nil {
				pw.prepErrs = append(pw.prepErrs, "SOL: "+rErr.Error())
			} else if !rev.SimulationOK {
				pw.prepErrs = append(pw.prepErrs, "SOL: "+nonEmpty(rev.SimulationError, "simulation failed"))
			} else {
				revCopy := rev
				pw.solRev = &revCopy
				manifestItems = append(manifestItems, custody.BatchManifestItem{
					WalletID:  w.ID,
					ReviewID:  rev.ID,
					Operation: rev.Operation,
					TxDigest:  rev.TxDigest,
				})
			}
		}
		if len(pw.tokenSweeps) == 0 && pw.solRev == nil {
			out.Items[itemIdx].Status = "failed"
			out.Items[itemIdx].Message = nonEmpty(strings.Join(pw.prepErrs, "; "), "consolidation failed")
			continue
		}
		preparedWallets = append(preparedWallets, pw)
	}
	out.TotalLamports = fmt.Sprintf("%d", totalLam)
	out.TotalSol = custody.FormatLamportsToSOL(totalLam)

	if req.DryRun || len(manifestItems) == 0 {
		return "batch-consolidate", nil, nil, out, nil
	}
	execFn := func(execCtx context.Context) (any, error) {
		for _, pw := range preparedWallets {
			var (
				didAny  bool
				lastSig string
				errMsgs = append([]string(nil), pw.prepErrs...)
			)
			for _, ts := range pw.tokenSweeps {
				tLed, teErr := svc.ExecuteNativeReview(execCtx, pw.walletID, ts.rev.ID, "batch-consolidate")
				if teErr != nil {
					errMsgs = append(errMsgs, fmt.Sprintf("%s: %v", ts.label, teErr))
					continue
				}
				didAny = true
				out.TokensConsolidated++
				lastSig = nonEmpty(tLed.TxSignature, ts.rev.ID)
				waitCustodyLedgerTerminal(execCtx, svc, pw.walletID, tLed, 20*time.Second)
			}
			if pw.solRev != nil {
				if led, eErr := svc.ExecuteNativeReview(execCtx, pw.walletID, pw.solRev.ID, "batch-consolidate"); eErr != nil {
					errMsgs = append(errMsgs, "SOL: "+eErr.Error())
				} else {
					didAny = true
					lastSig = nonEmpty(led.TxSignature, pw.solRev.ID)
				}
			}
			if didAny {
				out.Items[pw.itemIdx].Status = "executed"
				out.Items[pw.itemIdx].TxSignature = lastSig
				if len(errMsgs) > 0 {
					out.Items[pw.itemIdx].Message = "Partial consolidation (" + strings.Join(errMsgs, "; ") + ")"
				}
				out.ExecutedCount++
			} else {
				out.Items[pw.itemIdx].Status = "failed"
				out.Items[pw.itemIdx].Message = nonEmpty(strings.Join(errMsgs, "; "), "consolidation failed")
			}
		}
		return out, nil
	}
	return "batch-consolidate", manifestItems, execFn, out, nil
}

// ScanReclaimRent scans wallets (or an entire Cluster) for 0-balance SPL/Token-2022 accounts and optional dust
// to calculate exact reclaimable SOL rent (~0.00203928 SOL per closed token account).
func (s *Store) ScanReclaimRent(ctx context.Context, req RentReclaimRequest) (RentReclaimResponse, error) {
	_, _, execFn, immediate, err := s.prepareReclaimRent(ctx, req)
	if err != nil {
		return RentReclaimResponse{}, err
	}
	if execFn == nil {
		return immediate, nil
	}
	res, err := execFn(ctx)
	if err != nil {
		return RentReclaimResponse{}, err
	}
	return res.(RentReclaimResponse), nil
}

var devnetWENSATProtectedCoreMint = func() string {
	m, _ := onchain.WENMiningMintPDA(onchain.WENMiningDevnetProgramID, onchain.WENMiningDevnetLedgerID)
	return m
}()

func (s *Store) prepareReclaimRent(ctx context.Context, req RentReclaimRequest) (string, []custody.BatchManifestItem, func(context.Context) (any, error), RentReclaimResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return "", nil, nil, RentReclaimResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := svc.ListWallets(ctx)
	if err != nil {
		return "", nil, nil, RentReclaimResponse{}, err
	}
	targets, err := s.resolveTargetWallets(ctx, req.ClusterID, req.WalletIDs, allWallets)
	if err != nil {
		return "", nil, nil, RentReclaimResponse{}, err
	}
	if req.Execute {
		if s.isGlobalKillActive(ctx) {
			return "", nil, nil, RentReclaimResponse{}, errGlobalKillSwitchActive
		}
		for _, w := range targets {
			if w.Custody != custody.CustodyNativeSigner {
				continue
			}
			if err := s.checkMainnetCustodyAllowed(ctx, svc, w.ID); err != nil {
				return "", nil, nil, RentReclaimResponse{}, err
			}
		}
	}

	destAddr := ""
	if raw := strings.TrimSpace(req.DestinationVault); raw != "" {
		if strings.HasPrefix(raw, "@wallet:") {
			tid := strings.TrimPrefix(raw, "@wallet:")
			for _, w := range allWallets {
				if w.ID == tid {
					destAddr = w.PublicKey
					break
				}
			}
		} else if clean, _, vErr := custody.ValidateSolanaPublicAddress(raw); vErr == nil {
			destAddr = clean
		}
	}

	out := RentReclaimResponse{
		Executed:           req.Execute,
		DestinationAddress: destAddr,
		Items:              make([]RentReclaimAccountItem, 0),
	}
	type preparedReclaimOp struct {
		walletID  string
		rev       custody.WalletReview
		itemIdxs  []int
		isDust    bool
	}
	preparedOps := make([]preparedReclaimOp, 0)
	manifestItems := make([]custody.BatchManifestItem, 0)

	var totalRent uint64
	for _, w := range targets {
		if w.Custody != custody.CustodyNativeSigner {
			continue
		}
		out.ScannedWallets++
		// Fetch ALL token accounts including 0-balance ATAs (FetchBalance strips 0-balance accounts).
		closableToks, bErr := svc.FetchClosableTokenAccounts(ctx, w.ID)
		if bErr != nil {
			continue
		}
		if req.IncludeDust && len(closableToks) > 0 {
			if tokEng, tErr := s.solTokens(); tErr == nil && tokEng != nil {
				enriched := tokEng.EnrichBalance(ctx, custody.BalanceResult{
					WalletID:  w.ID,
					PublicKey: w.PublicKey,
					Cluster:   w.RPC.Cluster,
					Tokens:    closableToks,
				}, s.walletAccountReader(svc, w.ID))
				closableToks = enriched.Tokens
			}
		}
		type emptyCloseTarget struct {
			itemIdx      int
			mint         string
			tokenProgram string
		}
		type dustBurnTarget struct {
			itemIdx      int
			mint         string
			amountRaw    uint64
			decimals     uint8
			tokenProgram string
			valueUSD     float64
		}
		emptyForWallet := make([]emptyCloseTarget, 0)
		dustForWallet := make([]dustBurnTarget, 0)
		confirmBurnSet := make(map[string]bool, len(req.ConfirmBurnMints))
		for _, m := range req.ConfirmBurnMints {
			if clean := strings.TrimSpace(m); clean != "" {
				confirmBurnSet[clean] = true
			}
		}
		for _, tok := range closableToks {
			isEmpty := tok.AmountRaw == 0
			isProtectedMint := tok.Mint == onchain.SOL ||
				tok.Mint == onchain.USDC ||
				tok.Mint == onchain.USDT ||
				tok.Mint == onchain.JitoSOLMainnetMint ||
				tok.Mint == onchain.MarinadeMSOLMainnetMint ||
				tok.Mint == onchain.FcodStakingDevnetMint ||
				tok.Mint == onchain.WENMiningMainnetBTCMint ||
				tok.Mint == onchain.WENMiningDevnetBTCMint ||
				tok.Mint == onchain.WENMiningDevnetQABTCMint ||
				tok.Mint == onchain.WENMiningDevnetQAMint ||
				(devnetWENSATProtectedCoreMint != "" && tok.Mint == devnetWENSATProtectedCoreMint)
			isPricedDust := tok.ValueUSD > 0 && tok.ValueUSD < 0.01
			isExplicitBurn := confirmBurnSet[tok.Mint]
			// Fail-closed: never auto-burn an unpriced token (ValueUSD == 0) unless explicitly listed in ConfirmBurnMints.
			isDust := !isEmpty && req.IncludeDust && !isProtectedMint && (isPricedDust || isExplicitBurn)
			if !isEmpty && !isDust {
				continue
			}
			kind := "empty_ata"
			if isDust {
				kind = "dust_token"
			}
			totalRent += solanaTokenAccountRentLamports
			item := RentReclaimAccountItem{
				WalletID:     w.ID,
				WalletName:   w.Name,
				Mint:         tok.Mint,
				Symbol:       nonEmpty(tok.Symbol, tok.Mint[:min(6, len(tok.Mint))]),
				TokenProgram: nonEmpty(tok.TokenProgram, "spl-token"),
				BalanceHuman: nonEmpty(tok.AmountHuman, "0"),
				Kind:         kind,
				RentLamports: fmt.Sprintf("%d", solanaTokenAccountRentLamports),
				RentSol:      custody.FormatLamportsToSOL(solanaTokenAccountRentLamports),
				Status:       "planned",
			}
			idx := len(out.Items)
			out.Items = append(out.Items, item)
			if req.Execute && isEmpty {
				emptyForWallet = append(emptyForWallet, emptyCloseTarget{
					itemIdx:      idx,
					mint:         tok.Mint,
					tokenProgram: tok.TokenProgram,
				})
			} else if req.Execute && isDust {
				dustForWallet = append(dustForWallet, dustBurnTarget{
					itemIdx:      idx,
					mint:         tok.Mint,
					amountRaw:    tok.AmountRaw,
					decimals:     tok.Decimals,
					tokenProgram: tok.TokenProgram,
					valueUSD:     tok.ValueUSD,
				})
			}
		}
		if req.Execute && len(emptyForWallet) > 0 {
			const maxCloseBatch = 16
			for start := 0; start < len(emptyForWallet); start += maxCloseBatch {
				end := start + maxCloseBatch
				if end > len(emptyForWallet) {
					end = len(emptyForWallet)
				}
				chunk := emptyForWallet[start:end]
				var (
					rev  custody.WalletReview
					rErr error
				)
				if len(chunk) == 1 {
					rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
						WalletID:     w.ID,
						Operation:    "solana.closeTokenAccount",
						Mint:         chunk[0].mint,
						TokenProgram: chunk[0].tokenProgram,
						Destination:  destAddr,
					})
				} else {
					closeLegs := make([]custody.BatchCloseInput, 0, len(chunk))
					for _, ec := range chunk {
						closeLegs = append(closeLegs, custody.BatchCloseInput{
							Mint:         ec.mint,
							TokenProgram: ec.tokenProgram,
						})
					}
					rev, rErr = svc.PrepareReview(ctx, custody.PrepareReviewRequest{
						WalletID:           w.ID,
						Operation:          "solana.batchCloseTokenAccount",
						Destination:        destAddr,
						BatchCloseAccounts: closeLegs,
					})
				}
				if rErr != nil {
					for _, ec := range chunk {
						out.Items[ec.itemIdx].Status = "failed"
						out.Items[ec.itemIdx].Message = rErr.Error()
					}
					continue
				}
				if !rev.SimulationOK {
					msg := nonEmpty(rev.SimulationError, "simulation failed")
					for _, ec := range chunk {
						out.Items[ec.itemIdx].Status = "failed"
						out.Items[ec.itemIdx].Message = msg
					}
					continue
				}
				idxs := make([]int, 0, len(chunk))
				for _, ec := range chunk {
					idxs = append(idxs, ec.itemIdx)
				}
				preparedOps = append(preparedOps, preparedReclaimOp{walletID: w.ID, rev: rev, itemIdxs: idxs, isDust: false})
				manifestItems = append(manifestItems, custody.BatchManifestItem{
					WalletID:  w.ID,
					ReviewID:  rev.ID,
					Operation: rev.Operation,
					TxDigest:  rev.TxDigest,
				})
			}
		}
		if req.Execute && len(dustForWallet) > 0 {
			const maxBurnBatch = 8
			for start := 0; start < len(dustForWallet); start += maxBurnBatch {
				end := start + maxBurnBatch
				if end > len(dustForWallet) {
					end = len(dustForWallet)
				}
				chunk := dustForWallet[start:end]
				burnLegs := make([]custody.BatchBurnCloseInput, 0, len(chunk))
				var totalDustUSD float64
				for _, dc := range chunk {
					if dc.valueUSD > 0 {
						totalDustUSD += dc.valueUSD
					}
					burnLegs = append(burnLegs, custody.BatchBurnCloseInput{
						Mint:         dc.mint,
						AmountRaw:    dc.amountRaw,
						Decimals:     dc.decimals,
						TokenProgram: dc.tokenProgram,
					})
				}
				rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
					WalletID:               w.ID,
					Operation:              "solana.burnAndCloseTokenAccount",
					Destination:            destAddr,
					EstimatedUSD:           totalDustUSD,
					BatchBurnCloseAccounts: burnLegs,
				})
				if rErr != nil {
					for _, dc := range chunk {
						out.Items[dc.itemIdx].Status = "failed"
						out.Items[dc.itemIdx].Message = rErr.Error()
					}
					continue
				}
				if !rev.SimulationOK {
					msg := nonEmpty(rev.SimulationError, "simulation failed")
					for _, dc := range chunk {
						out.Items[dc.itemIdx].Status = "failed"
						out.Items[dc.itemIdx].Message = msg
					}
					continue
				}
				idxs := make([]int, 0, len(chunk))
				for _, dc := range chunk {
					idxs = append(idxs, dc.itemIdx)
				}
				preparedOps = append(preparedOps, preparedReclaimOp{walletID: w.ID, rev: rev, itemIdxs: idxs, isDust: true})
				manifestItems = append(manifestItems, custody.BatchManifestItem{
					WalletID:  w.ID,
					ReviewID:  rev.ID,
					Operation: rev.Operation,
					TxDigest:  rev.TxDigest,
				})
			}
		}
	}
	out.ReclaimableAccounts = len(out.Items)
	out.TotalRentLamports = fmt.Sprintf("%d", totalRent)
	out.TotalRentSol = custody.FormatLamportsToSOL(totalRent)
	if !req.Execute || len(manifestItems) == 0 {
		return "rent-reclaim", nil, nil, out, nil
	}
	execFn := func(execCtx context.Context) (any, error) {
		for i, op := range preparedOps {
			led, eErr := svc.ExecuteNativeReview(execCtx, op.walletID, op.rev.ID, "rent-reclaim")
			if eErr != nil {
				for _, itemIdx := range op.itemIdxs {
					out.Items[itemIdx].Status = "failed"
					out.Items[itemIdx].Message = eErr.Error()
				}
				continue
			}
			sig := nonEmpty(led.TxSignature, op.rev.ID)
			for _, itemIdx := range op.itemIdxs {
				out.Items[itemIdx].Status = "executed"
				out.Items[itemIdx].TxSignature = sig
				if op.isDust {
					out.Items[itemIdx].Message = "Burned dust & reclaimed rent"
				}
				out.ClosedCount++
			}
			if i+1 < len(preparedOps) && preparedOps[i+1].walletID == op.walletID {
				waitCustodyLedgerTerminal(execCtx, svc, op.walletID, led, 20*time.Second)
			}
		}
		return out, nil
	}
	return "rent-reclaim", manifestItems, execFn, out, nil
}

func (h *HTTPHandler) handleWalletClustersAndBatchAPI(w http.ResponseWriter, r *http.Request, token, rel string) {
	ctx := r.Context()
	switch {
	case rel == "clusters":
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		list, err := h.store.ListWalletClusters(ctx)
		if err != nil {
			writeError(w, 500, "clusters unavailable")
			return
		}
		writeJSON(w, 200, map[string]any{"clusters": list, "count": len(list)})

	case rel == "clusters/create":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		callCtx := ctx
		if h.hasAnyOwnerAuth(ctx) {
			authCtx, ok := h.requireStepUpCtx(w, r, token, "wallet-create", "*")
			if !ok {
				return
			}
			callCtx = authCtx
		}
		var req CreateWalletClusterRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		cluster, wallets, err := h.store.CreateWalletCluster(callCtx, req)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"cluster": cluster, "wallets": wallets})

	case rel == "clusters/import-recovery":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		callCtx := ctx
		if h.hasAnyOwnerAuth(ctx) {
			authCtx, ok := h.requireStepUpCtx(w, r, token, "restore", "*")
			if !ok {
				return
			}
			callCtx = authCtx
		}
		var in struct {
			Archive    json.RawMessage `json:"archive"`
			Passphrase string          `json:"passphrase"`
			Name       string          `json:"name,omitempty"`
			Count      int             `json:"count,omitempty"`
			Role       string          `json:"role,omitempty"`
			RPCURL     string          `json:"rpcUrl,omitempty"`
		}
		if !httpapi.DecodeStrictJSON(w, r, 64*1024, &in) {
			return
		}
		cluster, wallets, err := h.store.ImportWalletClusterHDRootRecovery(callCtx, in.Archive, in.Passphrase, in.Name, in.Count, in.Role, in.RPCURL)
		if err != nil {
			writeCustodyError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"cluster": cluster, "wallets": wallets})

	case strings.HasPrefix(rel, "clusters/"):
		tail := strings.TrimPrefix(rel, "clusters/")
		if strings.HasSuffix(tail, "/derive") {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			callCtx := ctx
			if h.hasAnyOwnerAuth(ctx) {
				authCtx, ok := h.requireStepUpCtx(w, r, token, "wallet-create", "*")
				if !ok {
					return
				}
				callCtx = authCtx
			}
			cid := strings.TrimSuffix(tail, "/derive")
			var in struct {
				Name   string `json:"name,omitempty"`
				RPCURL string `json:"rpcUrl,omitempty"`
			}
			if r.ContentLength > 0 {
				if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
					return
				}
			}
			cluster, derived, err := h.store.DeriveNextWalletInCluster(callCtx, cid, in.Name, in.RPCURL)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 201, map[string]any{"cluster": cluster, "wallet": derived})
			return
		}
		if strings.HasSuffix(tail, "/export-recovery") {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			cid := strings.TrimSuffix(tail, "/export-recovery")
			var in struct {
				Passphrase string `json:"passphrase"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			callCtx := ctx
			if h.hasAnyOwnerAuth(ctx) {
				// Look up the HD root ID so step-up binds to the exact root target.
				targetID := cid
				if list, lErr := h.store.ListWalletClusters(ctx); lErr == nil {
					for _, c := range list {
						if c.ID == cid && c.HDRootID != "" {
							targetID = c.HDRootID
							break
						}
					}
				}
				authCtx, ok := h.requireStepUpCtx(w, r, token, "backup", targetID)
				if !ok {
					return
				}
				callCtx = authCtx
			}
			archive, fp, err := h.store.ExportWalletClusterHDRootRecovery(callCtx, cid, in.Passphrase)
			if err != nil {
				writeCustodyError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"archive": json.RawMessage(archive), "fingerprint": fp})
			return
		}
		if strings.HasSuffix(tail, "/freeze") {
			if r.Method != http.MethodPost {
				writeError(w, 405, "method not allowed")
				return
			}
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			cid := strings.TrimSuffix(tail, "/freeze")
			var in struct {
				Frozen bool   `json:"frozen"`
				Reason string `json:"reason,omitempty"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 8*1024, &in) {
				return
			}
			callCtx := ctx
			if !in.Frozen && h.hasAnyOwnerAuth(ctx) {
				authCtx, ok := h.requireStepUpCtx(w, r, token, "unfreeze-cluster", "*")
				if !ok {
					return
				}
				callCtx = authCtx
			}
			cluster, updated, err := h.store.SetWalletClusterFreeze(callCtx, cid, in.Frozen, in.Reason)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "not found") {
					writeError(w, 404, err.Error())
				} else {
					writeCustodyError(w, err)
				}
				return
			}
			writeJSON(w, 200, map[string]any{"cluster": cluster, "updatedWallets": updated})
			return
		}
		if r.Method == http.MethodPatch && !strings.Contains(tail, "/") {
			if !h.v2Mutation(w, r, token, true) {
				return
			}
			var in struct {
				Name string `json:"name"`
			}
			if !httpapi.DecodeStrictJSON(w, r, 4*1024, &in) {
				return
			}
			cluster, err := h.store.RenameWalletCluster(ctx, tail, in.Name)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "not found") {
					writeError(w, 404, err.Error())
				} else {
					writeError(w, 400, err.Error())
				}
				return
			}
			writeJSON(w, 200, map[string]any{"cluster": cluster})
			return
		}
		if r.Method == http.MethodDelete {
			if !h.v2Mutation(w, r, token, false) {
				return
			}
			if err := h.store.DeleteWalletCluster(ctx, tail); err != nil {
				writeError(w, 404, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"deleted": true, "id": tail})
			return
		}
		writeError(w, 405, "method not allowed")

	case rel == "batch/disperse":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req BatchDisperseRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.prepareBatchDisperse(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.RunBatchDisperse(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "batch/consolidate":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req BatchConsolidateRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.prepareBatchConsolidate(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.RunBatchConsolidate(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "batch/reclaim-rent":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req RentReclaimRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		if req.Execute && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.prepareReclaimRent(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.ScanReclaimRent(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	case rel == "batch/swap":
		if r.Method != http.MethodPost {
			writeError(w, 405, "method not allowed")
			return
		}
		if !h.v2Mutation(w, r, token, true) {
			return
		}
		var req BatchSwapRequest
		if !httpapi.DecodeStrictJSON(w, r, 32*1024, &req) {
			return
		}
		if !req.DryRun && h.hasAnyOwnerAuth(ctx) {
			h.executeManifestBoundBatch(w, r, token, rel, req, func(pCtx context.Context) (string, []custody.BatchManifestItem, func(context.Context) (any, error), any, error) {
				actor, items, execFn, imm, err := h.store.prepareBatchSolanaSwap(pCtx, req)
				return actor, items, execFn, imm, err
			})
			return
		}
		res, err := h.store.RunBatchSolanaSwap(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	default:
		writeError(w, 404, "not found")
	}
}
