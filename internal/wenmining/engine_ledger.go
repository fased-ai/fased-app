package wenmining

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/fased-ai/fased-app/internal/custody"
)

func actorForAutonomous(auto bool, taskID string) string {
	if !auto {
		return "owner"
	}
	if clean := strings.TrimSpace(taskID); clean != "" {
		return "task:" + clean
	}
	return "mining-engine"
}

func (e *Engine) recordEntry(ctx context.Context, walletID, cluster string, slot uint64, shardID uint8, page uint32, row uint8, nonce uint64, revealed, solEscape bool, kind string, sel *uint8, strat string, sol, sat, btc float64, saltHex, sig, status string) {
	_ = e.recordEntryWithID(ctx, walletID, cluster, slot, shardID, page, row, nonce, revealed, solEscape, kind, sel, strat, sol, sat, btc, saltHex, sig, status)
}

func (e *Engine) recordEntryWithID(ctx context.Context, walletID, cluster string, slot uint64, shardID uint8, page uint32, row uint8, nonce uint64, revealed, solEscape bool, kind string, sel *uint8, strat string, sol, sat, btc float64, saltHex, sig, status string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	id := "ment-" + hex.EncodeToString(b[:])
	nowSec := e.now().UTC().Unix()
	var selVal any
	if sel != nil {
		selVal = int(*sel)
	}
	sealedSalt := ""
	if strings.TrimSpace(saltHex) != "" {
		var err error
		sealedSalt, err = e.sealSalt(walletID, cluster, slot, nonce, saltHex)
		if err != nil {
			// Never silently store unsealed plaintext salt hex on seal error.
			sealedSalt = ""
		}
	}
	revInt, escInt := 0, 0
	if revealed {
		revInt = 1
	}
	if solEscape {
		escInt = 1
	}
	_, _ = e.db.ExecContext(ctx, `
INSERT INTO mining_entries(id, wallet_id, cluster, round_slot, shard_id, page, entry_row, nonce, revealed, sol_escape, kind, selection, strategy_id, amount_sol, amount_sat, amount_btc, salt_hex, tx_signature, status, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, walletID, cluster, int64(slot), int(shardID), int(page), int(row), int64(nonce), revInt, escInt, kind, selVal, strat, sol, sat, btc, sealedSalt, sig, status, nowSec,
	)
	return id
}

func (e *Engine) ListEntries(ctx context.Context, walletID string, limit int) ([]EntryHistoryItem, error) {
	return e.listEntriesFiltered(ctx, "", walletID, limit)
}

func (e *Engine) ListEntriesForCluster(ctx context.Context, cluster, walletID string, limit int) ([]EntryHistoryItem, error) {
	return e.listEntriesFiltered(ctx, normalizeCluster(cluster), walletID, limit)
}

func (e *Engine) listEntriesFiltered(ctx context.Context, cluster, walletID string, limit int) ([]EntryHistoryItem, error) {
	if limit <= 0 {
		limit = 200
	} else if limit > 1000 {
		limit = 1000
	}
	query := `SELECT id, wallet_id, cluster, round_slot, kind, selection, strategy_id, amount_sol, amount_sat, amount_btc, tx_signature, status, created_at FROM mining_entries`
	var clauses []string
	var args []any
	if clean := strings.TrimSpace(walletID); clean != "" {
		clauses = append(clauses, `wallet_id = ?`)
		args = append(args, clean)
	}
	if strings.TrimSpace(cluster) != "" {
		clauses = append(clauses, `cluster = ?`)
		args = append(args, cluster)
	}
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]EntryHistoryItem, 0)
	for rows.Next() {
		var item EntryHistoryItem
		var sel sql.NullInt64
		if err := rows.Scan(&item.ID, &item.WalletID, &item.Cluster, &item.RoundSlot, &item.Kind, &sel, &item.StrategyID, &item.AmountSOL, &item.AmountSAT, &item.AmountBTC, &item.TxSignature, &item.Status, &item.CreatedAt); err != nil {
			return nil, err
		}
		if sel.Valid && sel.Int64 >= 0 && sel.Int64 <= 4 {
			v := uint8(sel.Int64)
			item.Selection = &v
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// CreateSession opens and persists a local or managed WEN mining session.
func (e *Engine) CreateSession(ctx context.Context, in SessionRecord) (SessionRecord, error) {
	c := normalizeCluster(in.Cluster)
	if c == "mainnet-beta" && !e.IsMainnetEnabled(ctx) {
		return SessionRecord{}, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if !e.IsMiningEnabled() {
		return SessionRecord{}, errors.New("activate mining before starting a mining session")
	}
	if e.IsMiningStopping() {
		return SessionRecord{}, errors.New("mining is stopping; resume mining before starting new sessions")
	}
	if !e.fixture && IsAutoSessionMode(in.Mode) && strings.TrimSpace(in.WalletID) == "" {
		return SessionRecord{}, errors.New("walletId is required for autonomous mining sessions")
	}
	if wid := strings.TrimSpace(in.WalletID); wid != "" && e.custody != nil {
		if w, wErr := e.custody.GetWallet(ctx, wid); wErr == nil {
			if w.Policy.Archived {
				return SessionRecord{}, fmt.Errorf("%w: wallet is archived", custody.ErrPolicyDenied)
			}
			if w.Policy.Draining {
				return SessionRecord{}, fmt.Errorf("%w: wallet is draining from mining; new sessions are disabled", custody.ErrPolicyDenied)
			}
			if w.Policy.Frozen {
				return SessionRecord{}, fmt.Errorf("%w: wallet is frozen", custody.ErrPolicyDenied)
			}
		}
	}
	now := e.now().UTC().Unix()
	var b [6]byte
	_, _ = rand.Read(b[:])
	roundsCount := in.RoundsCount
	if roundsCount <= 0 {
		roundsCount = max(1, len(in.SelectedSlots))
	}
	perRound := in.PerRoundSOL
	if perRound <= 0 {
		perRound = 0.02
	}
	deposit := in.DepositSOL
	if deposit <= 0 {
		deposit = float64(roundsCount) * perRound
	}
	schedMode := normalizeScheduleMode(in.ScheduleMode)
	startMode := normalizeStartMode(in.StartMode)
	var sanitizedPipe *PipelineSpec
	if in.Pipeline != nil {
		cleanP := SanitizePipeline(*in.Pipeline)
		sanitizedPipe = &cleanP
		if in.PerRoundSOL <= 0 && cleanP.Sizing.PerRoundSol > 0 {
			perRound = cleanP.Sizing.PerRoundSol
		}
		if in.RoundsCount <= 0 && len(in.SelectedSlots) == 0 && cleanP.Schedule.DurationHours > 0 {
			roundsCount = max(1, (cleanP.Schedule.DurationHours*6)/max(1, cleanP.Schedule.EveryN))
		}
		if in.DepositSOL <= 0 {
			deposit = float64(roundsCount) * perRound
		}
	}
	selectedSlots := append([]uint64(nil), in.SelectedSlots...)
	startSlot := in.StartSlot
	if len(selectedSlots) == 0 && roundsCount > 0 && roundsCount <= 144 {
		cur := e.CurrentRound(ctx, c)
		var offset uint64
		switch startMode {
		case "next":
			offset = 1
		case "plus2":
			offset = 2
		default:
			// Match WEN SESSION_ENTRY_LEAD_MS (30s before the 60s commit cutoff => RemainingSec <= 90)
			if cur.RemainingSec <= 90 || (cur.EndsAt > 0 && now >= cur.EndsAt-90) {
				offset = 1
			}
		}
		if cur.RoundSlot > 0 {
			base := cur.RoundSlot + offset
			if startSlot == 0 {
				startSlot = base
			}
			// If a pipeline filters by a UTC sessionWindow (asia/london/ny), keep selectedSlots dynamic
			// so dispatchActiveSessionsForWallet evaluates live windows until RoundsPlayed == RoundsCount.
			if sanitizedPipe == nil || sanitizedPipe.Schedule.SessionWindow == "all" {
				cadence := in.ScheduleCadence
				if sanitizedPipe != nil && sanitizedPipe.Schedule.EveryN > 1 && cadence <= 0 {
					cadence = sanitizedPipe.Schedule.EveryN
				}
				seed := strings.TrimSpace(in.ScheduleSeed)
				if seed == "" {
					seed = hex.EncodeToString(b[:])
				}
				offsets := computeScheduleOffsets(schedMode, roundsCount, in.ScheduleHours, cadence, in.ScheduleCycleOn, in.ScheduleCycleOff, in.SchedulePerDay, seed)
				selectedSlots = make([]uint64, 0, len(offsets))
				for _, off := range offsets {
					selectedSlots = append(selectedSlots, base+off)
				}
			}
		}
	}
	skipWarn := ""
	if deposit < float64(roundsCount)*perRound*0.99 {
		skipWarn = "Deposit below total scheduled commitment; later rounds will rely on rolling SOL returns."
	}
	normMode := normalizeMode(in.Mode)
	if normMode == "auto" && !e.IsSelfKeeperEnabled() {
		skMsg := "Auto-Mining (Self-Keeper) is currently Off — toggle Auto-Mining On to dispatch rounds automatically."
		if skipWarn != "" {
			skipWarn += " " + skMsg
		} else {
			skipWarn = skMsg
		}
	}
	rec := SessionRecord{
		ID:              "msess-" + hex.EncodeToString(b[:]),
		WalletID:        strings.TrimSpace(in.WalletID),
		WalletHandle:    strings.TrimSpace(in.WalletHandle),
		Cluster:         c,
		StrategyID:      NormalizeSessionStrategyID(in.StrategyID),
		Mode:            normMode,
		Status:          "active",
		ScheduleMode:    schedMode,
		HorizonLabel:    nonEmptyStr(in.HorizonLabel, "4h"),
		StartMode:       startMode,
		SelectedSlots:   selectedSlots,
		RoundsCount:     roundsCount,
		PerRoundSOL:     perRound,
		DepositSOL:      deposit,
		RollingBudget:   in.RollingBudget,
		SkipRiskWarning: skipWarn,
		AutoClaim:       in.AutoClaim,
		StopOnReversal:  in.StopOnReversal,
		Curve:           NormalizeCurve(in.Curve),
		Pipeline:        sanitizedPipe,
		StartSlot:       startSlot,
		SessionRef:      in.SessionRef,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	raw, _ := json.Marshal(rec)
	if _, err := e.db.ExecContext(
		ctx,
		`INSERT INTO mining_sessions(id, wallet_id, wallet_handle, cluster, strategy_id, mode, status, payload_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, rec.WalletID, rec.WalletHandle, rec.Cluster, rec.StrategyID, rec.Mode, rec.Status, string(raw), rec.CreatedAt, rec.UpdatedAt,
	); err != nil {
		return SessionRecord{}, err
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: rec.Cluster, SessionID: rec.ID})
	if rec.Mode == "auto" && e.keeperWakeCh != nil {
		select {
		case e.keeperWakeCh <- struct{}{}:
		default:
		}
	}
	return rec, nil
}

// DepositSession tops up an existing managed WEN mining session budget.
func (e *Engine) DepositSession(ctx context.Context, id string, depositSOL float64) (SessionRecord, error) {
	if depositSOL <= 0 {
		return SessionRecord{}, errors.New("depositSol must be positive")
	}
	var raw string
	if err := e.db.QueryRowContext(ctx, `SELECT payload_json FROM mining_sessions WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw); err != nil {
		return SessionRecord{}, errors.New("mining session not found")
	}
	var rec SessionRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return SessionRecord{}, err
	}
	rec.DepositSOL += depositSOL
	rec.SkipRiskWarning = ""
	rec.UpdatedAt = e.now().UTC().Unix()
	up, _ := json.Marshal(rec)
	if _, err := e.db.ExecContext(ctx, `UPDATE mining_sessions SET payload_json = ?, updated_at = ? WHERE id = ?`, string(up), rec.UpdatedAt, rec.ID); err != nil {
		return SessionRecord{}, err
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: rec.Cluster, SessionID: rec.ID})
	if rec.Mode == "auto" && e.keeperWakeCh != nil {
		select {
		case e.keeperWakeCh <- struct{}{}:
		default:
		}
	}
	return rec, nil
}

func (e *Engine) ListSessions(ctx context.Context) ([]SessionRecord, error) {
	return e.ListSessionsForWallet(ctx, "")
}

func (e *Engine) ListSessionsForWallet(ctx context.Context, walletID string) ([]SessionRecord, error) {
	return e.listSessionsFiltered(ctx, "", walletID)
}

func (e *Engine) ListSessionsForCluster(ctx context.Context, cluster, walletID string) ([]SessionRecord, error) {
	return e.listSessionsFiltered(ctx, normalizeCluster(cluster), walletID)
}

func (e *Engine) listSessionsFiltered(ctx context.Context, cluster, walletID string) ([]SessionRecord, error) {
	wid := strings.TrimPrefix(strings.TrimSpace(walletID), "@wallet:")
	var (
		rows *sql.Rows
		err  error
	)
	query := `SELECT payload_json FROM mining_sessions`
	var clauses []string
	var args []any
	if wid != "" {
		clauses = append(clauses, `wallet_id = ?`)
		args = append(args, wid)
	}
	if strings.TrimSpace(cluster) != "" {
		clauses = append(clauses, `cluster = ?`)
		args = append(args, cluster)
	}
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, ` AND `)
	}
	query += ` ORDER BY created_at DESC LIMIT 50`
	rows, err = e.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionRecord, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec SessionRecord
		if json.Unmarshal([]byte(raw), &rec) == nil {
			out = append(out, rec)
		}
	}
	return out, rows.Err()
}

func (e *Engine) SetSessionStatus(ctx context.Context, id, nextStatus string) (SessionRecord, error) {
	var raw string
	if err := e.db.QueryRowContext(ctx, `SELECT payload_json FROM mining_sessions WHERE id = ?`, strings.TrimSpace(id)).Scan(&raw); err != nil {
		return SessionRecord{}, errors.New("mining session not found")
	}
	var rec SessionRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return SessionRecord{}, err
	}
	rec.Status = nextStatus
	rec.UpdatedAt = e.now().UTC().Unix()
	up, _ := json.Marshal(rec)
	if _, err := e.db.ExecContext(ctx, `UPDATE mining_sessions SET status = ?, payload_json = ?, updated_at = ? WHERE id = ?`, rec.Status, string(up), rec.UpdatedAt, rec.ID); err != nil {
		return SessionRecord{}, err
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: rec.Cluster, SessionID: rec.ID})
	if rec.Mode == "auto" && e.keeperWakeCh != nil {
		select {
		case e.keeperWakeCh <- struct{}{}:
		default:
		}
	}
	return rec, nil
}

// SubmitSessionOp prepares and executes an on-chain WEN mining SessionState lifecycle tx
// (open, deposit, stop, or close) through Custody V2 RoleMining enforcement.
func (e *Engine) SubmitSessionOp(ctx context.Context, walletID, cluster, action string, ref, firstSlot, lastSlot uint64, expiresAt int64, maxEntry, maxTurnover, depositLamports uint64, strategyRootHex string, returnToBudget, autonomous bool) (custody.WalletReview, *custody.LedgerEntry, error) {
	c := normalizeCluster(cluster)
	bind := e.resolveClusterBinding(ctx, c)
	if c == "mainnet-beta" && !bind.Enabled {
		return custody.WalletReview{}, nil, fmt.Errorf("%w: %s", custody.ErrPolicyDenied, MainnetGateMessage)
	}
	if e.custody == nil {
		return custody.WalletReview{}, nil, errors.New("custody backend unavailable")
	}
	rtb := returnToBudget
	rev, err := e.custody.PrepareReview(ctx, custody.PrepareReviewRequest{
		WalletID:    walletID,
		Operation:   custody.MiningOpSession,
		AmountRaw:   depositLamports,
		IsBotOrAuto: autonomous,
		Venue:       "wen-mining",
		WENMining: &custody.WENMiningRequest{
			Cluster:         c,
			ProgramID:       bind.ProgramID,
			LedgerID:        bind.LedgerID,
			SessionAction:   action,
			SessionRef:      ref,
			FirstSlot:       firstSlot,
			LastSlot:        lastSlot,
			ExpiresAt:       expiresAt,
			MaxEntry:        maxEntry,
			MaxTurnover:     maxTurnover,
			StrategyRootHex: strategyRootHex,
			ReturnToBudget:  &rtb,
			AmountLamports:  depositLamports,
		},
	})
	if err != nil {
		return custody.WalletReview{}, nil, err
	}
	entry, execErr := e.custody.ExecuteNativeReview(ctx, walletID, rev.ID, actorForAutonomous(autonomous, ""))
	if execErr != nil {
		return rev, nil, execErr
	}
	e.publish(MiningEvent{Event: "session.updated", Cluster: c})
	return rev, &entry, nil
}

// GetJournalNotes returns all SQLite-persisted trading journal notes & setup tags for one wallet & cluster.
func (e *Engine) GetJournalNotes(ctx context.Context, cluster, walletID string) (map[uint64]JournalNoteRecord, error) {
	out := map[uint64]JournalNoteRecord{}
	if e == nil || e.db == nil {
		return out, nil
	}
	c := normalizeCluster(cluster)
	wid := strings.TrimSpace(walletID)
	if wid == "" {
		wid = "_default"
	}
	rows, err := e.db.QueryContext(ctx, `
SELECT round_slot, note, tags_json, updated_at
FROM mining_journal_notes
WHERE cluster = ? AND wallet_id = ?
ORDER BY round_slot DESC
LIMIT 1000`, c, wid)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var rec JournalNoteRecord
		var tagsRaw string
		if sErr := rows.Scan(&rec.RoundSlot, &rec.Note, &tagsRaw, &rec.UpdatedAt); sErr != nil {
			continue
		}
		var tags []string
		_ = json.Unmarshal([]byte(tagsRaw), &tags)
		if tags == nil {
			tags = []string{}
		}
		rec.Tags = tags
		out[rec.RoundSlot] = rec
	}
	return out, rows.Err()
}

// UpsertJournalNote creates, updates, or clears one round's persistent trading journal note & tags.
func (e *Engine) UpsertJournalNote(ctx context.Context, cluster, walletID string, roundSlot uint64, note string, tags []string) (JournalNoteRecord, error) {
	if e == nil || e.db == nil {
		return JournalNoteRecord{}, errors.New("mining store unavailable")
	}
	c := normalizeCluster(cluster)
	wid := strings.TrimSpace(walletID)
	if wid == "" {
		wid = "_default"
	}
	cleanNote := truncateRunes(strings.TrimSpace(note), 2000)
	cleanTags := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, rawTag := range tags {
		t := truncateRunes(strings.TrimSpace(rawTag), 32)
		if t == "" {
			continue
		}
		k := strings.ToLower(t)
		if seen[k] {
			continue
		}
		seen[k] = true
		cleanTags = append(cleanTags, t)
		if len(cleanTags) >= 12 {
			break
		}
	}
	nowSec := e.now().UTC().Unix()
	if cleanNote == "" && len(cleanTags) == 0 {
		_, err := e.db.ExecContext(ctx, `DELETE FROM mining_journal_notes WHERE cluster = ? AND wallet_id = ? AND round_slot = ?`, c, wid, int64(roundSlot))
		return JournalNoteRecord{RoundSlot: roundSlot, Note: "", Tags: []string{}, UpdatedAt: nowSec}, err
	}
	tagsBytes, _ := json.Marshal(cleanTags)
	_, err := e.db.ExecContext(ctx, `
INSERT INTO mining_journal_notes(cluster, wallet_id, round_slot, note, tags_json, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(cluster, wallet_id, round_slot) DO UPDATE SET
  note = excluded.note,
  tags_json = excluded.tags_json,
  updated_at = excluded.updated_at`,
		c, wid, int64(roundSlot), cleanNote, string(tagsBytes), nowSec,
	)
	return JournalNoteRecord{
		RoundSlot: roundSlot,
		Note:      cleanNote,
		Tags:      cleanTags,
		UpdatedAt: nowSec,
	}, err
}

func computeScheduleOffsets(mode string, maximum, hours, cadence, cycleOn, cycleOff, perDay int, seed string) []uint64 {
	if maximum <= 0 {
		return nil
	}
	if maximum == 1 {
		return []uint64{0}
	}
	h := hours
	if h < 1 {
		h = 24
	}
	if h > 720 {
		h = 720
	}
	size := h * 6
	if size < maximum {
		size = maximum
	}
	switch mode {
	case "cycle":
		on := max(1, cycleOn)
		off := max(1, cycleOff)
		period := on + off
		out := make([]uint64, 0, min(maximum, size))
		for i := 0; i < size && len(out) < maximum; i++ {
			if i%period < on {
				out = append(out, uint64(i))
			}
		}
		return out
	case "random":
		days := max(1, (size+143)/144)
		dayTarget := perDay
		if dayTarget <= 0 {
			dayTarget = max(1, (maximum+days-1)/days)
		}
		sum := sha256.Sum256([]byte("wen-sched:" + seed))
		s := [4]uint32{
			binary.LittleEndian.Uint32(sum[0:4]),
			binary.LittleEndian.Uint32(sum[4:8]),
			binary.LittleEndian.Uint32(sum[8:12]),
			binary.LittleEndian.Uint32(sum[12:16]),
		}
		if s == [4]uint32{} {
			s[0] = 1
		}
		rotl := func(x uint32, k int) uint32 { return (x << k) | (x >> (32 - k)) }
		nextU32 := func() uint32 {
			res := rotl(s[1]*5, 7) * 9
			t := s[1] << 9
			s[2] ^= s[0]
			s[3] ^= s[1]
			s[1] ^= s[2]
			s[0] ^= s[3]
			s[2] ^= t
			s[3] = rotl(s[3], 11)
			return res
		}
		out := make([]uint64, 0, min(maximum, size))
		for d := 0; d < size && len(out) < maximum; d += 144 {
			end := min(size, d+144)
			chunk := make([]int, 0, end-d)
			for slot := d; slot < end; slot++ {
				chunk = append(chunk, slot)
			}
			for i := len(chunk) - 1; i > 0; i-- {
				j := int(nextU32() % uint32(i+1))
				chunk[i], chunk[j] = chunk[j], chunk[i]
			}
			take := min(dayTarget, len(chunk))
			picked := slices.Clone(chunk[:take])
			sort.Ints(picked)
			for _, slot := range picked {
				if len(out) >= maximum {
					break
				}
				out = append(out, uint64(slot))
			}
		}
		return out
	default: // "every", "choose" fallback
		step := max(1, cadence)
		out := make([]uint64, 0, maximum)
		for i := 0; i < maximum; i++ {
			out = append(out, uint64(i*step))
		}
		return out
	}
}
