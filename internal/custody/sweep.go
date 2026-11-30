package custody

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ExportRawKeyMaterial returns the wallet's private key in Base58 (Phantom/Backpack) and
// Solana CLI [u8;64] JSON format. MUST ONLY be exposed over Local owner.sock behind fresh
// owner step-up auth and explicit custody-reduction acknowledgment (NEVER on app.sock or Remote VPS).
func (s *Service) ExportRawKeyMaterial(ctx context.Context, walletID string, acknowledgeCustodyReduction bool) (RawKeyExport, error) {
	if !acknowledgeCustodyReduction {
		return RawKeyExport{}, errors.New("explicit custody-reduction acknowledgment is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	w, err := s.getWalletLocked(ctx, walletID)
	if err != nil {
		return RawKeyExport{}, err
	}
	if w.Custody != CustodyNativeSigner {
		return RawKeyExport{}, fmt.Errorf("%w: only native signer wallets have exportable private keys", ErrRoleDenied)
	}
	var kn, kc []byte
	if err := s.db.QueryRowContext(ctx, `SELECT key_nonce, key_ciphertext FROM wallet_keys WHERE wallet_id = ?`, w.ID).Scan(&kn, &kc); err != nil {
		return RawKeyExport{}, err
	}
	seed, err := s.openBytes("custody-key:"+w.ID+":"+w.PublicKey, kn, kc)
	if err != nil {
		return RawKeyExport{}, err
	}
	priv := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	defer clear(priv)

	cliArr := make([]int, len(priv))
	for i, b := range priv {
		cliArr[i] = int(b)
	}
	b58 := Base58Encode(priv)
	s.appendAuditLocked(ctx, w.ID, "raw_key_revealed", "owner-local-ui", "Revealed private key in Local workstation UI with explicit risk acknowledgment", w.Policy.PolicyHash)
	return RawKeyExport{
		WalletID:         w.ID,
		PublicKey:        w.PublicKey,
		Base58PrivateKey: b58,
		SolanaCLIJSON:    cliArr,
	}, nil
}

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
	if sp.Destination != "" {
		resolved, _, handleForm, rErr := s.resolveDestinationAddressLocked(ctx, sp.Destination)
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

	reserve := sp.KeepReserveLamports
	if w.Policy.MinReserveLamports > reserve {
		reserve = w.Policy.MinReserveLamports
	}
	const feeBuffer uint64 = 5_000
	trigger := sp.TriggerAboveLamports
	if trigger < reserve+feeBuffer {
		trigger = reserve + feeBuffer
	}

	var sweepLamports uint64
	if bal.Lamports > trigger && bal.Lamports > reserve+feeBuffer {
		excess := bal.Lamports - reserve - feeBuffer
		pct := uint64(sp.SweepPercent)
		if pct == 0 || pct > 100 {
			pct = 100
		}
		sweepLamports = (excess * pct) / 100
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
			pct := uint64(sp.SweepPercent)
			if pct == 0 || pct > 100 {
				pct = 100
			}
			amt := (tok.AmountRaw * pct) / 100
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
