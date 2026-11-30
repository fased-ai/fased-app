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
)

const solanaTokenAccountRentLamports uint64 = 2_039_280 // ~0.00203928 SOL per SPL / Token-2022 account

// WalletCluster groups 2..25 HD-indexed Solana wallets under one shared label, role, and batch policy.
type WalletCluster struct {
	ID                 string   `json:"id"`
	Name               string   `json:"name"`
	Role               string   `json:"role"` // trading | agent | mining | vault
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
	DryRun           bool     `json:"dryRun"`
}

type BatchConsolidateResponse struct {
	DryRun             bool                `json:"dryRun"`
	DestinationAddress string              `json:"destinationAddress"`
	TotalLamports      string              `json:"totalLamports"`
	TotalSol           string              `json:"totalSol"`
	ExecutedCount      int                 `json:"executedCount"`
	Items              []BatchTransferItem `json:"items"`
}

type RentReclaimRequest struct {
	ClusterID        string   `json:"clusterId,omitempty"`
	WalletIDs        []string `json:"walletIds,omitempty"`
	IncludeDust      bool     `json:"includeDust,omitempty"`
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

	created := make([]custody.WalletPublic, 0, req.Count)
	walletIDs := make([]string, 0, req.Count)
	for i := 0; i < req.Count; i++ {
		wName := fmt.Sprintf("%s #%d", name, i+1)
		w, cErr := svc.CreateNativeWallet(ctx, wName, role, strings.TrimSpace(req.RPCURL))
		if cErr != nil {
			return WalletCluster{}, created, fmt.Errorf("create cluster wallet #%d: %w", i+1, cErr)
		}
		if perTxLamports > 0 || dailyLamports > 0 || strings.TrimSpace(req.ApprovalMode) != "" {
			pol := w.Policy
			if perTxLamports > 0 {
				pol.SOLCap.MaxPerTxRaw = perTxLamports
			}
			if dailyLamports > 0 {
				pol.SOLCap.MaxDailyRaw = dailyLamports
			}
			if m := strings.ToLower(strings.TrimSpace(req.ApprovalMode)); m == custody.ApprovalManualReview || m == custody.ApprovalSemiAuto || m == custody.ApprovalBoundedAuto {
				pol.ApprovalMode = m
			}
			if updated, uErr := svc.UpdatePolicy(ctx, w.ID, pol, true, w.Policy.PolicyHash, "cluster-create"); uErr == nil {
				w = updated
			}
		}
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
	for _, wid := range list[idx].WalletIDs {
		if _, fErr := svc.SetFreeze(ctx, wid, frozen, nonEmpty(strings.TrimSpace(reason), "Cluster freeze"), "owner-cluster"); fErr == nil {
			updated++
		}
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
	for _, w := range allWallets {
		if len(wanted) == 0 || wanted[w.ID] {
			out = append(out, w)
		}
	}
	return out, nil
}

func (s *Store) RunBatchDisperse(ctx context.Context, req BatchDisperseRequest) (BatchDisperseResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return BatchDisperseResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := svc.ListWallets(ctx)
	if err != nil {
		return BatchDisperseResponse{}, err
	}
	var src *custody.WalletPublic
	for i := range allWallets {
		if allWallets[i].ID == strings.TrimSpace(req.SourceWalletID) {
			src = &allWallets[i]
			break
		}
	}
	if src == nil {
		return BatchDisperseResponse{}, errors.New("sourceWalletId not found")
	}
	if src.Custody != custody.CustodyNativeSigner {
		return BatchDisperseResponse{}, errors.New("batch disperse requires a native signer source wallet")
	}

	targets, err := s.resolveTargetWallets(ctx, req.ClusterID, req.TargetWalletIDs, allWallets)
	if err != nil {
		return BatchDisperseResponse{}, err
	}
	filteredTargets := make([]custody.WalletPublic, 0, len(targets))
	for _, w := range targets {
		if w.ID != src.ID && w.PublicKey != src.PublicKey {
			filteredTargets = append(filteredTargets, w)
		}
	}
	if len(filteredTargets) == 0 {
		return BatchDisperseResponse{}, errors.New("at least one target wallet distinct from source is required")
	}

	srcBal, err := svc.FetchBalance(ctx, src.ID)
	if err != nil {
		return BatchDisperseResponse{}, fmt.Errorf("fetch source balance: %w", err)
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
			return BatchDisperseResponse{}, errors.New("valid positive totalSol required for equal mode")
		}
		equalEach = totalLam / uint64(len(filteredTargets))
		if equalEach == 0 {
			return BatchDisperseResponse{}, errors.New("totalSol is too small to split across targets")
		}
	}

	var targetBalLam uint64
	if mode == "smart_top_up" {
		tLam, pErr := custody.ParseHumanSOLToLamports(req.TargetBalanceSol)
		if pErr != nil || tLam == 0 {
			return BatchDisperseResponse{}, errors.New("valid positive targetBalanceSol required for smart_top_up mode")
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

	var totalNeeded uint64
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
					return BatchDisperseResponse{}, fmt.Errorf("invalid custom amount for %s: %w", tw.Name, pErr)
				}
				amt = v
			}
		case "smart_top_up":
			tb, bErr := svc.FetchBalance(ctx, tw.ID)
			if bErr == nil {
				curStr = custody.FormatLamportsToSOL(tb.Lamports)
				if tb.Lamports < targetBalLam {
					amt = targetBalLam - tb.Lamports
				}
			} else {
				amt = targetBalLam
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
		if req.DryRun {
			item.Status = "planned"
			item.Message = fmt.Sprintf("Ready to send %s SOL", item.AmountSol)
			out.Items = append(out.Items, item)
			continue
		}
		rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:    src.ID,
			Operation:   "solana.nativeTransfer",
			Destination: tw.PublicKey,
			AmountRaw:   amt,
		})
		if rErr != nil {
			item.Status = "failed"
			item.Message = rErr.Error()
			out.Items = append(out.Items, item)
			continue
		}
		if !rev.SimulationOK {
			item.Status = "failed"
			item.Message = nonEmpty(rev.SimulationError, "simulation failed")
			out.Items = append(out.Items, item)
			continue
		}
		led, eErr := svc.ExecuteNativeReview(ctx, src.ID, rev.ID, "batch-disperse")
		if eErr != nil {
			item.Status = "failed"
			item.Message = eErr.Error()
		} else {
			item.Status = "executed"
			item.TxSignature = nonEmpty(led.TxSignature, rev.ID)
			out.ExecutedCount++
		}
		out.Items = append(out.Items, item)
	}

	const gasReserve uint64 = 2_000_000
	out.TotalLamports = fmt.Sprintf("%d", totalNeeded)
	out.TotalSol = custody.FormatLamportsToSOL(totalNeeded)
	out.SufficientBalance = srcBal.Lamports >= totalNeeded+gasReserve
	return out, nil
}

func (s *Store) RunBatchConsolidate(ctx context.Context, req BatchConsolidateRequest) (BatchConsolidateResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return BatchConsolidateResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := svc.ListWallets(ctx)
	if err != nil {
		return BatchConsolidateResponse{}, err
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
			return BatchConsolidateResponse{}, errors.New("destination vault wallet not found")
		}
	} else {
		clean, _, vErr := custody.ValidateSolanaPublicAddress(rawDest)
		if vErr != nil {
			return BatchConsolidateResponse{}, errors.New("destinationVault must be @wallet:<id> or Solana Base58 address")
		}
		destAddr = clean
	}

	reserve := uint64(5_000_000) // default keep 0.005 SOL
	if strings.TrimSpace(req.KeepReserveSol) != "" {
		v, pErr := custody.ParseHumanSOLToLamports(req.KeepReserveSol)
		if pErr != nil {
			return BatchConsolidateResponse{}, fmt.Errorf("invalid keepReserveSol: %w", pErr)
		}
		reserve = v
	}

	sources, err := s.resolveTargetWallets(ctx, req.ClusterID, req.SourceWalletIDs, allWallets)
	if err != nil {
		return BatchConsolidateResponse{}, err
	}

	out := BatchConsolidateResponse{
		DryRun:             req.DryRun,
		DestinationAddress: destAddr,
		Items:              make([]BatchTransferItem, 0, len(sources)),
	}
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
		item := BatchTransferItem{
			WalletID:       w.ID,
			WalletName:     w.Name,
			Address:        w.PublicKey,
			CurrentSol:     custody.FormatLamportsToSOL(bal.Lamports),
			AmountLamports: fmt.Sprintf("%d", sweep),
			AmountSol:      custody.FormatLamportsToSOL(sweep),
		}
		if sweep == 0 {
			item.Status = "skipped"
			item.Message = "Balance at or below reserve"
			out.Items = append(out.Items, item)
			continue
		}
		totalLam += sweep
		if req.DryRun {
			item.Status = "planned"
			item.Message = fmt.Sprintf("Ready to consolidate %s SOL", item.AmountSol)
			out.Items = append(out.Items, item)
			continue
		}
		rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
			WalletID:    w.ID,
			Operation:   "solana.nativeTransfer",
			Destination: destAddr,
			AmountRaw:   sweep,
		})
		if rErr != nil {
			item.Status = "failed"
			item.Message = rErr.Error()
			out.Items = append(out.Items, item)
			continue
		}
		if !rev.SimulationOK {
			item.Status = "failed"
			item.Message = nonEmpty(rev.SimulationError, "simulation failed")
			out.Items = append(out.Items, item)
			continue
		}
		led, eErr := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "batch-consolidate")
		if eErr != nil {
			item.Status = "failed"
			item.Message = eErr.Error()
		} else {
			item.Status = "executed"
			item.TxSignature = nonEmpty(led.TxSignature, rev.ID)
			out.ExecutedCount++
		}
		out.Items = append(out.Items, item)
	}
	out.TotalLamports = fmt.Sprintf("%d", totalLam)
	out.TotalSol = custody.FormatLamportsToSOL(totalLam)
	return out, nil
}

// ScanReclaimRent scans wallets (or an entire Cluster) for 0-balance SPL/Token-2022 accounts and optional dust
// to calculate exact reclaimable SOL rent (~0.00203928 SOL per closed token account).
func (s *Store) ScanReclaimRent(ctx context.Context, req RentReclaimRequest) (RentReclaimResponse, error) {
	svc, err := s.custodyBackend()
	if err != nil || svc == nil {
		return RentReclaimResponse{}, errors.New("custody signer unavailable")
	}
	allWallets, err := svc.ListWallets(ctx)
	if err != nil {
		return RentReclaimResponse{}, err
	}
	targets, err := s.resolveTargetWallets(ctx, req.ClusterID, req.WalletIDs, allWallets)
	if err != nil {
		return RentReclaimResponse{}, err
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
	var totalRent uint64
	for _, w := range targets {
		if w.Custody != custody.CustodyNativeSigner {
			continue
		}
		out.ScannedWallets++
		bal, bErr := svc.FetchBalance(ctx, w.ID)
		if bErr != nil {
			continue
		}
		for _, tok := range bal.Tokens {
			isEmpty := tok.AmountRaw == 0
			isDust := !isEmpty && req.IncludeDust && tok.ValueUSD > 0 && tok.ValueUSD < 0.01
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
			if req.Execute {
				if !isEmpty {
					item.Status = "skipped"
					item.Message = "Burn/swap non-zero dust before CloseAccount"
				} else {
					rev, rErr := svc.PrepareReview(ctx, custody.PrepareReviewRequest{
						WalletID:     w.ID,
						Operation:    "solana.closeTokenAccount",
						Mint:         tok.Mint,
						TokenProgram: tok.TokenProgram,
						Destination:  destAddr,
					})
					if rErr != nil {
						item.Status = "failed"
						item.Message = rErr.Error()
					} else if !rev.SimulationOK {
						item.Status = "failed"
						item.Message = nonEmpty(rev.SimulationError, "simulation failed")
					} else if led, eErr := svc.ExecuteNativeReview(ctx, w.ID, rev.ID, "rent-reclaim"); eErr != nil {
						item.Status = "failed"
						item.Message = eErr.Error()
					} else {
						item.Status = "executed"
						item.TxSignature = nonEmpty(led.TxSignature, rev.ID)
						out.ClosedCount++
					}
				}
			}
			out.Items = append(out.Items, item)
		}
	}
	out.ReclaimableAccounts = len(out.Items)
	out.TotalRentLamports = fmt.Sprintf("%d", totalRent)
	out.TotalRentSol = custody.FormatLamportsToSOL(totalRent)
	return out, nil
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
		if hasPW, _ := h.store.hasPassword(ctx); hasPW {
			if _, ok := h.requireStepUpCtx(w, r, token, "wallet-create", "*"); !ok {
				return
			}
		}
		var req CreateWalletClusterRequest
		if !httpapi.DecodeStrictJSON(w, r, 16*1024, &req) {
			return
		}
		cluster, wallets, err := h.store.CreateWalletCluster(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 201, map[string]any{"cluster": cluster, "wallets": wallets})

	case strings.HasPrefix(rel, "clusters/"):
		tail := strings.TrimPrefix(rel, "clusters/")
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
			cluster, updated, err := h.store.SetWalletClusterFreeze(ctx, cid, in.Frozen, in.Reason)
			if err != nil {
				writeError(w, 404, err.Error())
				return
			}
			writeJSON(w, 200, map[string]any{"cluster": cluster, "updatedWallets": updated})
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
		if !req.DryRun {
			if hasPW, _ := h.store.hasPassword(ctx); hasPW {
				if _, ok := h.requireStepUpCtx(w, r, token, "execute", req.SourceWalletID); !ok {
					return
				}
			}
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
		if !req.DryRun {
			if hasPW, _ := h.store.hasPassword(ctx); hasPW {
				if _, ok := h.requireStepUpCtx(w, r, token, "execute", "*"); !ok {
					return
				}
			}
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
		if req.Execute {
			if hasPW, _ := h.store.hasPassword(ctx); hasPW {
				if _, ok := h.requireStepUpCtx(w, r, token, "execute", "*"); !ok {
					return
				}
			}
		}
		res, err := h.store.ScanReclaimRent(ctx, req)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		writeJSON(w, 200, res)

	default:
		writeError(w, 404, "not found")
	}
}
