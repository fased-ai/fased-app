package custody

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// PlanWalletSweep evaluates a wallet's SweepPolicy against its live SOL and SPL/Token-2022 balances.
func (s *Service) PlanWalletSweep(ctx context.Context, walletID string) (SweepPlan, error) {
	s.mu.Lock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		s.mu.Unlock()
		return SweepPlan{}, err
	}
	var destAddr, destLabel string
	var sp SweepPolicy
	if w.Policy.Sweep != nil {
		sp = NormalizeSweepPolicy(*w.Policy.Sweep)
	}
	if sp.Enabled {
		if w.Role == RoleWatch || w.Role == RoleVault || w.Custody != CustodyNativeSigner || w.Policy.Frozen || w.Policy.Archived || w.Policy.Draining {
			s.mu.Unlock()
			return SweepPlan{WalletID: w.ID, Enabled: true, Reason: "Wallet cannot be swept"}, nil
		}
		if s.hasUnresolvedBroadcastLocked(ctx, w.ID) {
			s.mu.Unlock()
			return SweepPlan{WalletID: w.ID, Enabled: true, Reason: "Reconcile the outstanding wallet transfer first"}, nil
		}
	}
	if sp.Destination != "" {
		resolved, _, handleForm, rErr := s.transferDestinationLocked(ctx, w, sp.Destination)
		if rErr != nil {
			s.mu.Unlock()
			return SweepPlan{
				WalletID: w.ID,
				Enabled:  sp.Enabled,
				Eligible: false,
				Reason:   rErr.Error(),
			}, nil
		}
		destAddr = resolved
		destLabel = firstStr(handleForm, resolved)
		if strings.HasPrefix(handleForm, "@wallet:") {
			if target, tErr := s.getWalletLocked(ctx, strings.TrimPrefix(handleForm, "@wallet:")); tErr == nil {
				destLabel = target.Name
			}
		}
	}
	s.mu.Unlock()

	if !sp.Enabled {
		return SweepPlan{
			WalletID: w.ID,
			Enabled:  false,
			Eligible: false,
			Reason:   "Auto-sweep is not enabled on this wallet",
		}, nil
	}
	if destAddr == "" {
		return SweepPlan{
			WalletID: w.ID,
			Enabled:  true,
			Eligible: false,
			Reason:   "Configure a Vault or cold destination address",
		}, nil
	}
	if destAddr == w.PublicKey {
		return SweepPlan{
			WalletID:    w.ID,
			Enabled:     true,
			Eligible:    false,
			Destination: destAddr,
			Reason:      "Sweep destination cannot be the same wallet",
		}, nil
	}

	bal, err := s.FetchBalance(ctx, w.ID)
	if err != nil {
		return SweepPlan{}, err
	}

	if bal.WalletID != w.ID || bal.PublicKey != w.PublicKey || bal.Cluster != w.RPC.Cluster {
		return SweepPlan{}, fmt.Errorf("%w: sweep balance scope changed", ErrPolicyDenied)
	}
	reserve := sp.KeepReserveLamports
	if w.Policy.MinReserveLamports > reserve {
		reserve = w.Policy.MinReserveLamports
	}
	const feeBuffer uint64 = 5_000
	// Compare before subtracting so even a maximum uint64 reserve fails closed.
	// A token-only sweep must also leave the SOL fee buffer intact.
	if bal.Lamports <= reserve || bal.Lamports-reserve <= feeBuffer {
		return SweepPlan{WalletID: w.ID, Enabled: true, Destination: destAddr, Reason: "Balance does not cover reserve and fee buffer"}, nil
	}
	trigger := max(sp.TriggerAboveLamports, reserve+feeBuffer)
	pct := uint64(sp.SweepPercent)
	if pct == 0 || pct > 100 {
		pct = 100
	}
	portion := func(amount uint64) uint64 { return (amount/100)*pct + (amount%100)*pct/100 }
	var sweepLamports uint64
	if bal.Lamports > trigger {
		sweepLamports = portion(bal.Lamports - reserve - feeBuffer)
	}

	var tokenSweeps []SweepTokenItem
	if sp.SweepTokens {
		for _, tok := range bal.Tokens {
			if tok.AmountRaw == 0 {
				continue
			}
			if len(sp.SweepTokenMints) > 0 && !slices.Contains(sp.SweepTokenMints, tok.Mint) {
				continue
			}
			amt := portion(tok.AmountRaw)
			if amt == 0 {
				continue
			}
			tokenSweeps = append(tokenSweeps, SweepTokenItem{
				Mint:         tok.Mint,
				TokenProgram: tok.TokenProgram,
				Symbol:       tok.Symbol,
				Decimals:     tok.Decimals,
				AmountRaw:    amt,
				AmountHuman:  FormatRawAmount(amt, tok.Decimals),
			})
		}
	}

	// Each additional SPL transaction must also fit, including a potential destination account.
	if len(tokenSweeps) > 0 {
		const tokenAccountRent = 2_039_280
		fees := uint64(len(tokenSweeps)) * (feeBuffer + tokenAccountRent)
		room := bal.Lamports - reserve - feeBuffer
		if room < fees {
			return SweepPlan{WalletID: w.ID, Enabled: true, Reason: "Insufficient fee and rent reserve for token sweeps"}, nil
		}
		if sweepLamports > 0 {
			sweepLamports = portion(room - fees)
		}
	}
	eligible := sweepLamports > 0 || len(tokenSweeps) > 0
	reason := ""
	if !eligible {
		reason = fmt.Sprintf("Balance (%s SOL) is within your %s SOL reserve / trigger threshold", bal.SOL, FormatLamportsToSOL(trigger))
	}
	return SweepPlan{
		WalletID:         w.ID,
		Enabled:          true,
		Eligible:         eligible,
		Reason:           reason,
		Destination:      destAddr,
		DestinationLabel: destLabel,
		CurrentLamports:  bal.Lamports,
		ReserveLamports:  reserve,
		SweepLamports:    sweepLamports,
		SweepSOL:         FormatLamportsToSOL(sweepLamports),
		TokenSweeps:      tokenSweeps,
	}, nil
}

// SameWalletNetwork compares the networks pinned by the signer, independent of RPC host.
func SameWalletNetwork(a, b WalletPublic) bool {
	return a.RPC.Cluster != "" && a.RPC.GenesisHash != "" && a.RPC.Cluster == b.RPC.Cluster && a.RPC.GenesisHash == b.RPC.GenesisHash
}

// Resolve both a handle and its literal public key against the same signer scope.
// An unknown public address still requires the ordinary destination policy.
func (s *Service) transferDestinationLocked(ctx context.Context, source WalletPublic, raw string) (string, [32]byte, string, error) {
	addr, key, handle, err := s.resolveDestinationAddressLocked(ctx, raw)
	if err != nil {
		return "", key, "", err
	}
	var id string
	err = s.db.QueryRowContext(ctx, "SELECT id FROM wallets WHERE public_key = ?", addr).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return addr, key, handle, nil
	}
	if err != nil {
		return "", key, "", err
	}
	target, err := s.getWalletLocked(ctx, id)
	if err != nil {
		return "", key, "", err
	}
	if source.ID != target.ID && !SameWalletNetwork(source, target) {
		return "", key, "", fmt.Errorf("%w: wallet network mismatch", ErrPolicyDenied)
	}
	return addr, key, handle, nil
}
