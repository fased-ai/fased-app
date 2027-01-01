package custody

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Only public transaction facts belong here. Never persist a replayable packet.
const evmIntentSchema = `CREATE TABLE IF NOT EXISTS evm_transfer_intents (
 ledger_id TEXT PRIMARY KEY REFERENCES evm_ledger(id),
 from_address TEXT NOT NULL COLLATE NOCASE,
 chain_id INTEGER NOT NULL,
 nonce TEXT NOT NULL,
 token_contract TEXT NOT NULL,
 reserved_wei TEXT NOT NULL,
 day_utc TEXT NOT NULL,
 proof TEXT NOT NULL,
 UNIQUE(from_address,chain_id,nonce)
)`

// Older signers also labeled lost responses "failed". Only a verified
// on-chain revert is conclusive. Unknown legacy outcomes stay held.
const unresolvedEVM = `(state NOT IN ('confirmed','failed') OR
 (kind IN ('native_transfer','erc20_transfer') AND state='failed' AND error_msg!='EVM transaction reverted on-chain'))`

// A damaged or incomplete restore must not make a reservation disappear.
const orphanedTransfer = `SELECT 1 FROM evm_transfer_intents i
 LEFT JOIN evm_ledger e ON e.id=i.ledger_id AND e.chain_id=i.chain_id
 WHERE e.id IS NULL`
const missingTransferLedger = ` OR EXISTS(` + orphanedTransfer + ` AND i.from_address=?)`

func (s *Service) reserveTransferLocked(ctx context.Context, w EVMWalletPublic, e EVMLedgerEntry, nonce uint64, contract, day, proof, actor string, native, units *big.Int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var held bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM evm_ledger WHERE wallet_id=? AND chain_id=? AND `+unresolvedEVM+`)`+missingTransferLedger, w.ID, e.ChainID, w.Address).Scan(&held); err != nil {
		return err
	}
	if held {
		return fmt.Errorf("%w: unresolved EVM transaction", ErrPolicyDenied)
	}
	if err = adjustEVMDailyUsage(ctx, tx, w.ID, e.ChainID, day, native, 1); err != nil {
		return err
	}
	if contract != "" {
		if err = adjustEVMTokenDailyUsage(ctx, tx, w.ID, e.ChainID, contract, day, units, 1); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO evm_ledger (id,wallet_id,chain_id,tx_hash,to_address,asset_symbol,amount_raw,kind,state,error_msg,created_at)
 VALUES(?,?,?,?,?,?,?,?,'unknown','',?)`, e.ID, w.ID, e.ChainID, e.TxHash, e.ToAddress, e.AssetSymbol, e.AmountRaw, e.Kind, e.CreatedAt); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO evm_transfer_intents(ledger_id,from_address,chain_id,nonce,token_contract,reserved_wei,day_utc,proof) VALUES(?,?,?,?,?,?,?,?)`, e.ID, w.Address, e.ChainID, strconv.FormatUint(nonce, 10), contract, native.String(), day, proof); err != nil {
		return err
	}
	if err = s.appendAuditExecLocked(ctx, tx, w.ID, "evm_tx_reserved", firstStr(actor, "owner"), "Reserved "+e.ID+" hash="+e.TxHash, proof); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) finishTransfer(ctx context.Context, e EVMLedgerEntry, state, actor string) (EVMLedgerEntry, error) {
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return e, errors.New("custody store closed")
	}
	tx, err := s.db.BeginTx(commit, nil)
	if err != nil {
		return e, err
	}
	defer tx.Rollback()
	msg := ""
	if state == "failed" {
		msg = "EVM transaction reverted on-chain"
	}
	result, err := tx.ExecContext(commit, `UPDATE evm_ledger SET state=?,error_msg=? WHERE id=? AND wallet_id=? AND chain_id=? AND tx_hash=? AND `+unresolvedEVM, state, msg, e.ID, e.WalletID, e.ChainID, e.TxHash)
	if err != nil {
		return e, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return e, errors.New("EVM transfer changed during verification")
	}
	if err = s.appendAuditExecLocked(commit, tx, e.WalletID, "evm_tx_"+state, firstStr(actor, "owner"), e.ID+" hash="+e.TxHash, ""); err != nil {
		return e, err
	}
	if err = tx.Commit(); err != nil {
		return e, err
	}
	e.State, e.ErrorMsg = state, msg
	if msg != "" {
		return e, errors.New(msg)
	}
	return e, nil
}

func transferReceipt(ctx context.Context, client *http.Client, ep, hash string) string {
	var receipt struct {
		Hash   string `json:"transactionHash"`
		Status string `json:"status"`
	}
	if err := evmJSONRPCCall(ctx, client, ep, "eth_getTransactionReceipt", []any{hash}, &receipt); err == nil && strings.EqualFold(receipt.Hash, hash) {
		switch receipt.Status {
		case "0x1":
			return "confirmed"
		case "0x0":
			return "failed"
		}
	}
	return ""
}

// The wallet dispatch lock spans both reconciliation and submission. Even a
// terminal lookup consumes this attempt: another payment needs fresh review.
func (s *Service) checkTransferPending(ctx context.Context, client *http.Client, ep, wallet string, chain uint64) error {
	e := EVMLedgerEntry{WalletID: wallet, ChainID: chain}
	s.mu.Lock()
	if s.closed || s.db == nil {
		s.mu.Unlock()
		return errors.New("custody store closed")
	}
	err := s.db.QueryRowContext(ctx, `SELECT id,tx_hash,state FROM evm_ledger WHERE wallet_id=? AND chain_id=? AND kind IN ('native_transfer','erc20_transfer') AND `+unresolvedEVM+` ORDER BY created_at,id LIMIT 1`, wallet, chain).Scan(&e.ID, &e.TxHash, &e.State)
	s.mu.Unlock()
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	state := transferReceipt(ctx, client, ep, e.TxHash)
	if state == "" {
		return fmt.Errorf("%w: previous EVM transfer %s awaiting verification", ErrPolicyDenied, e.TxHash)
	}
	if _, err = s.finishTransfer(ctx, e, state, "reconciliation"); err != nil {
		return err
	}
	return fmt.Errorf("%w: previous EVM transfer %s confirmed, review before sending again", ErrPolicyDenied, e.TxHash)
}

func (s *Service) broadcastTransfer(ctx context.Context, client *http.Client, ep string, raw []byte, e EVMLedgerEntry, actor string) (EVMLedgerEntry, error) {
	var received string
	err := evmJSONRPCCall(ctx, client, ep, "eth_sendRawTransaction", []any{"0x" + hex.EncodeToString(raw)}, &received)
	if err != nil || !strings.EqualFold(received, e.TxHash) {
		// Never trust a returned replacement hash or release funds on RPC text.
		return e, fmt.Errorf("EVM transfer %s awaiting verification", e.TxHash)
	}
	state := transferReceipt(ctx, client, ep, e.TxHash)
	if state == "" {
		state = "broadcast"
	}
	return s.finishTransfer(ctx, e, state, actor)
}
