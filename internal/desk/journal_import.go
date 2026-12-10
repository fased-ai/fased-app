package desk

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	maxJournalImportBytes = 2 * 1024 * 1024
	maxJournalImportRows  = 1000
)

var (
	tagUnsafeRe = regexp.MustCompile(`[^a-z0-9_-]+`)
	multiDashRe = regexp.MustCompile(`-{2,}`)
)

func normalizeSingleTag(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = tagUnsafeRe.ReplaceAllString(s, "-")
	s = multiDashRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-_")
	if len(s) > 32 {
		s = multiDashRe.ReplaceAllString(s[:32], "-")
		s = strings.Trim(s, "-_")
	}
	return s
}

func normalizeTags(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, min(8, len(raw)))
	for _, r := range raw {
		for _, part := range strings.Split(r, ",") {
			tag := normalizeSingleTag(part)
			if tag == "" || seen[tag] {
				continue
			}
			seen[tag] = true
			out = append(out, tag)
			if len(out) >= 8 {
				return out
			}
		}
	}
	return out
}

// AnnotateJournalEntry updates user setup tags, strategy tags, and review notes on a journal record.
func (s *Service) AnnotateJournalEntry(ctx context.Context, id string, in JournalAnnotateInput) (JournalEntry, error) {
	rec, err := s.store.annotateJournal(ctx, id, in, s.now().UnixMilli())
	if err != nil {
		return JournalEntry{}, err
	}
	return rec, nil
}

// UpsertExternalJournalEntry inserts or refreshes an idempotent external ledger entry (Trade/HL/Solana/CSV)
// without clobbering existing user setup tags or notes.
func (s *Service) UpsertExternalJournalEntry(ctx context.Context, entry JournalEntry) (bool, error) {
	return s.store.upsertExternalJournal(ctx, entry)
}

// CreateJournalEntry validates and stores a manual or bar-replay closed trade record in desk_journal.
func (s *Service) CreateJournalEntry(ctx context.Context, in JournalCreateInput) (JournalEntry, error) {
	symbol := strings.ToUpper(strings.TrimSpace(in.Symbol))
	if symbol == "" || len(symbol) > 32 {
		return JournalEntry{}, errors.New("symbol must be 1-32 characters")
	}
	side := normalizeCSVSide(in.Side)
	if strings.TrimSpace(in.Side) == "" || (side != "BUY" && side != "SELL") {
		return JournalEntry{}, errors.New("side must be long/short/buy/sell")
	}
	entryPx := finiteFloat(in.EntryPrice)
	qty := finiteFloat(in.Quantity)
	if entryPx <= 0 || qty <= 0 {
		return JournalEntry{}, errors.New("entryPrice and quantity must be positive")
	}
	now := s.now().UnixMilli()
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = fmt.Sprintf("replay-%d-%s", now, strings.ToLower(symbol))
	}
	if !safeSlugPattern.MatchString(id) {
		return JournalEntry{}, fmt.Errorf("invalid journal entry id %q", id)
	}
	source := strings.ToLower(strings.TrimSpace(in.Source))
	if source == "" {
		source = "replay"
	}
	venue := strings.ToLower(strings.TrimSpace(in.Venue))
	if venue == "" {
		venue = "paper"
	}
	pnlUSD := finiteFloat(in.PnLUSD)
	feeUSD := finiteFloat(in.FeeUSD)
	outcome := strings.ToUpper(strings.TrimSpace(in.Outcome))
	if outcome == "" {
		outcome = classifyClosedOutcome(pnlUSD)
	}
	createdAt := in.CreatedAt
	if createdAt <= 0 {
		createdAt = now
	}
	closedAt := in.ClosedAt
	if closedAt <= 0 {
		closedAt = createdAt
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "paper"
	}
	shots, err := NormalizeScreenshots(in.Screenshots)
	if err != nil {
		return JournalEntry{}, err
	}
	entry := JournalEntry{
		ID:          id,
		CycleID:     id,
		Seat:        "USER",
		Source:      source,
		Venue:       venue,
		Symbol:      symbol,
		ScriptID:    source,
		Side:        side,
		Mode:        mode,
		Outcome:     outcome,
		EntryPrice:  roundPrice(entryPx),
		ExitPrice:   roundPrice(finiteFloat(in.ExitPrice)),
		StopPrice:   roundPrice(finiteFloat(in.StopPrice)),
		TargetPrice: roundPrice(finiteFloat(in.TargetPrice)),
		Quantity:    roundPrice(qty),
		FeeUSD:      math.Round(feeUSD*10000) / 10000,
		PnLUSD:      math.Round(pnlUSD*100) / 100,
		PnLR:        math.Round(finiteFloat(in.PnLR)*100) / 100,
		MAEUSD:      math.Round(math.Abs(finiteFloat(in.MAEUSD))*100) / 100,
		MFEUSD:      math.Round(math.Abs(finiteFloat(in.MFEUSD))*100) / 100,
		SetupTag:    normalizeSingleTag(in.SetupTag),
		Tags:        normalizeTags(in.Tags),
		Reason:      strings.TrimSpace(in.Reason),
		Notes:       strings.TrimSpace(in.Notes),
		Lesson:      strings.TrimSpace(in.Lesson),
		Screenshots: shots,
		CreatedAt:   createdAt,
		ClosedAt:    closedAt,
		UpdatedAt:   now,
	}
	if _, err := s.store.upsertExternalJournal(ctx, entry); err != nil {
		return JournalEntry{}, err
	}
	return entry, nil
}

// ImportJournalCSV parses Hyperliquid fills CSV or generic/Tradervue broker CSV exports and persists
// idempotent deduplicated entries into desk_journal.
func (s *Service) ImportJournalCSV(ctx context.Context, in JournalImportInput) (JournalImportResult, error) {
	rawCSV := strings.TrimSpace(in.CSV)
	if rawCSV == "" {
		return JournalImportResult{}, errors.New("CSV payload is required")
	}
	if len(rawCSV) > maxJournalImportBytes {
		return JournalImportResult{}, errors.New("CSV payload exceeds 2 MiB limit")
	}

	reader := csv.NewReader(strings.NewReader(rawCSV))
	reader.FieldsPerRecord = -1
	reader.TrimLeadingSpace = true

	headers, err := reader.Read()
	if err != nil {
		return JournalImportResult{}, fmt.Errorf("read CSV header: %w", err)
	}
	colIdx := buildHeaderIndex(headers)
	if !hasAnyKey(colIdx, "symbol", "ticker", "market", "coin", "instrument", "asset") {
		return JournalImportResult{}, errors.New("CSV must include a symbol/coin/ticker column")
	}

	defaultVenue := strings.ToLower(strings.TrimSpace(in.Venue))
	if defaultVenue == "" {
		defaultVenue = "hyperliquid"
	}
	defaultSetup := normalizeSingleTag(in.SetupTag)
	defaultTags := normalizeTags(in.Tags)

	var (
		imported int
		skipped  int
		warnings []string
		entries  = make([]JournalEntry, 0, 32)
		rowNum   = 1
	)
	for {
		rec, rErr := reader.Read()
		if errors.Is(rErr, io.EOF) {
			break
		}
		rowNum++
		if rErr != nil {
			skipped++
			if len(warnings) < 5 {
				warnings = append(warnings, fmt.Sprintf("row %d: %v", rowNum, rErr))
			}
			continue
		}
		if rowNum-1 > maxJournalImportRows {
			if len(warnings) < 5 {
				warnings = append(warnings, fmt.Sprintf("truncated after %d rows", maxJournalImportRows))
			}
			break
		}

		entry, ok := parseCSVTradeRow(colIdx, rec, defaultVenue, defaultSetup, defaultTags, s.now().UnixMilli())
		if !ok {
			skipped++
			continue
		}
		inserted, uErr := s.store.upsertExternalJournal(ctx, entry)
		if uErr != nil {
			skipped++
			if len(warnings) < 5 {
				warnings = append(warnings, fmt.Sprintf("row %d: %v", rowNum, uErr))
			}
			continue
		}
		if inserted {
			imported++
		} else {
			skipped++
		}
		entries = append(entries, entry)
	}

	if imported == 0 && skipped == 0 {
		return JournalImportResult{}, errors.New("CSV contained no data rows")
	}
	return JournalImportResult{
		Imported: imported,
		Skipped:  skipped,
		Warnings: warnings,
		Entries:  entries,
	}, nil
}

func buildHeaderIndex(headers []string) map[string]int {
	out := make(map[string]int, len(headers))
	for i, h := range headers {
		clean := strings.TrimPrefix(strings.TrimSpace(h), "\ufeff")
		clean = strings.ToLower(clean)
		clean = strings.NewReplacer(" ", "_", "-", "_", "(", "", ")", "", "/", "_").Replace(clean)
		if clean != "" {
			out[clean] = i
		}
	}
	return out
}

func hasAnyKey(idx map[string]int, keys ...string) bool {
	for _, k := range keys {
		if _, ok := idx[k]; ok {
			return true
		}
	}
	return false
}

func colVal(idx map[string]int, row []string, keys ...string) string {
	for _, k := range keys {
		pos, ok := idx[k]
		if ok && pos >= 0 && pos < len(row) {
			if v := strings.TrimSpace(row[pos]); v != "" {
				return v
			}
		}
	}
	return ""
}

func parseCSVNumber(raw string) float64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	s = strings.NewReplacer("$", "", ",", "", "%", "", "+", "").Replace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func parseCSVTimestampMillis(raw string, fallback int64) int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	if num, err := strconv.ParseInt(s, 10, 64); err == nil && num > 0 {
		if num < 1_000_000_000_000 {
			return num * 1000
		}
		return num
	}
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02T15:04:05",
		"2006-01-02",
		"01/02/2006 15:04:05",
		"01/02/2006",
		"2006/01/02 15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().UnixMilli()
		}
	}
	return fallback
}

func normalizeCSVSide(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case s == "b" || s == "buy" || s == "long" || strings.Contains(s, "long"):
		return "BUY"
	case s == "a" || s == "sell" || s == "short" || strings.Contains(s, "short"):
		return "SELL"
	default:
		if strings.TrimSpace(raw) == "" {
			return "BUY"
		}
		return strings.ToUpper(strings.TrimSpace(raw))
	}
}

func classifyClosedOutcome(pnlUSD float64) string {
	if pnlUSD > 0.0001 {
		return OutcomeClosedWin
	}
	if pnlUSD < -0.0001 {
		return OutcomeClosedLoss
	}
	return OutcomeClosedFlat
}

func parseCSVTradeRow(idx map[string]int, row []string, defaultVenue, defaultSetup string, defaultTags []string, nowMs int64) (JournalEntry, bool) {
	symRaw := colVal(idx, row, "symbol", "coin", "ticker", "market", "instrument", "asset")
	if symRaw == "" {
		return JournalEntry{}, false
	}
	sym := strings.ToUpper(strings.TrimSuffix(strings.TrimSuffix(symRaw, "-USDC"), "/USDC"))
	if len(sym) > 32 {
		sym = sym[:32]
	}
	venue := strings.ToLower(colVal(idx, row, "venue", "exchange", "broker"))
	if venue == "" {
		venue = defaultVenue
	}
	tsMs := parseCSVTimestampMillis(colVal(idx, row, "time", "timestamp", "closed_at", "opened_at", "date", "exec_time"), nowMs)
	side := normalizeCSVSide(colVal(idx, row, "dir", "direction", "side", "action"))
	entryPx := parseCSVNumber(colVal(idx, row, "entry_price", "entry", "avg_entry", "px", "price"))
	exitPx := parseCSVNumber(colVal(idx, row, "exit_price", "exit", "avg_exit"))
	qty := math.Abs(parseCSVNumber(colVal(idx, row, "quantity", "qty", "size", "sz", "amount")))
	feeUSD := math.Abs(parseCSVNumber(colVal(idx, row, "fee", "fee_usd", "commission")))
	pnlUSD := parseCSVNumber(colVal(idx, row, "closed_pnl", "closedpnl", "realized_pnl", "net_pnl", "pnl", "pnl_usd"))
	riskUSD := math.Abs(parseCSVNumber(colVal(idx, row, "risk", "risk_usd", "initial_risk")))
	if riskUSD == 0 && entryPx > 0 && qty > 0 {
		riskUSD = math.Max(1.0, entryPx*qty*0.02)
	}
	pnlR := 0.0
	if riskUSD > 0 && math.Abs(pnlUSD) > 0 {
		pnlR = pnlUSD / riskUSD
	}
	setup := normalizeSingleTag(colVal(idx, row, "setup", "setup_tag", "strategy", "script"))
	if setup == "" {
		setup = defaultSetup
	}
	rowTags := normalizeTags(append([]string{colVal(idx, row, "tags", "tag")}, defaultTags...))
	notes := colVal(idx, row, "notes", "note", "comment", "reason")
	dirNote := colVal(idx, row, "dir", "direction")
	if notes == "" && dirNote != "" {
		notes = dirNote
	}

	hashInput := fmt.Sprintf("%s|%s|%d|%s|%.8f|%.8f|%.6f|%.6f", venue, sym, tsMs, side, entryPx, qty, pnlUSD, feeUSD)
	sum := sha256.Sum256([]byte(hashInput))
	id := "csv_" + hex.EncodeToString(sum[:6])

	return JournalEntry{
		ID:           id,
		CycleID:      "csv_import",
		Seat:         SeatID("csv"),
		Source:       "csv",
		Venue:        venue,
		Symbol:       sym,
		ScriptID:     setup,
		Side:         side,
		Mode:         "imported",
		Outcome:      classifyClosedOutcome(pnlUSD),
		Score:        8.0,
		EntryPrice:   entryPx,
		ExitPrice:    exitPx,
		Quantity:     qty,
		RiskUSD:      riskUSD,
		FeeUSD:       feeUSD,
		PnLUSD:       pnlUSD,
		PnLR:         pnlR,
		ExpectedAvgR: pnlR,
		SetupTag:     setup,
		Tags:         rowTags,
		Reason:       "CSV import",
		Notes:        notes,
		CreatedAt:    tsMs,
		UpdatedAt:    nowMs,
	}, true
}
