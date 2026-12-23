package wallets

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fased-ai/fased-app/internal/custody"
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

func (s *Service) walletClustersPath() string {
	return filepath.Join(s.Dir, "wallet-clusters.json")
}

func (s *Service) loadWalletClustersLocked() ([]WalletCluster, error) {
	raw, err := os.ReadFile(s.walletClustersPath())
	if errors.Is(err, os.ErrNotExist) {
		return []WalletCluster{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []WalletCluster
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("decode wallet clusters: %w", err)
	}
	if list == nil {
		list = []WalletCluster{}
	}
	return list, nil
}

func (s *Service) saveWalletClustersLocked(list []WalletCluster) error {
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

func (s *Service) ListWalletClusters(_ context.Context) ([]WalletCluster, error) {
	walletClustersMu.Lock()
	defer walletClustersMu.Unlock()
	return s.loadWalletClustersLocked()
}

func (s *Service) CreateWalletCluster(ctx context.Context, req CreateWalletClusterRequest) (WalletCluster, []custody.WalletPublic, error) {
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
	svc, err := s.Backend()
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
func (s *Service) DeriveNextWalletInCluster(ctx context.Context, clusterID, name, rpcURL string) (WalletCluster, custody.WalletPublic, error) {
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
	svc, err := s.Backend()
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
func (s *Service) ExportWalletClusterHDRootRecovery(ctx context.Context, clusterID, passphrase string) ([]byte, string, error) {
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
	svc, err := s.Backend()
	if err != nil || svc == nil {
		return nil, "", errors.New("custody signer unavailable")
	}
	return svc.ExportEncryptedHDRootRecovery(ctx, hdRootID, passphrase, "owner")
}

// ImportWalletClusterHDRootRecovery imports an Argon2id+AES-256-GCM HD root recovery package and registers a WalletCluster.
func (s *Service) ImportWalletClusterHDRootRecovery(ctx context.Context, archiveRaw []byte, passphrase, name string, count int, role, rpcURL string) (WalletCluster, []custody.WalletPublic, error) {
	svc, err := s.Backend()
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

func (s *Service) SetWalletClusterFreeze(ctx context.Context, clusterID string, frozen bool, reason string) (WalletCluster, int, error) {
	svc, err := s.Backend()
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

func (s *Service) RenameWalletCluster(_ context.Context, clusterID, name string) (WalletCluster, error) {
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

func (s *Service) DeleteWalletCluster(_ context.Context, clusterID string) error {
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

func (s *Service) ResolveTargetWallets(ctx context.Context, clusterID string, explicitIDs []string, allWallets []custody.WalletPublic) ([]custody.WalletPublic, error) {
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
	addresses := make(map[[2]string]bool)
	for _, w := range allWallets {
		if implicitAll && w.Role == custody.RoleVault || !implicitAll && !wanted[w.ID] {
			continue
		}
		key := [2]string{w.RPC.Cluster, w.PublicKey}
		if w.PublicKey != "" && addresses[key] {
			return nil, custody.ErrPolicyConflict
		}
		addresses[key] = true
		delete(wanted, w.ID)
		out = append(out, w)
	}
	if len(wanted) > 0 {
		return nil, custody.ErrWalletNotFound
	}
	return out, nil
}
