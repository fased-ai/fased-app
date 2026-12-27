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
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fased-ai/fased-app/internal/accounting"
)

const (
	maxJournalImportBytes = 2 * 1024 * 1024
	maxJournalImportRows  = 2500
)

var (
	tagUnsafeRe  = regexp.MustCompile(`[^a-z0-9_-]+`)
	multiDashRe  = regexp.MustCompile(`-{2,}`)
	solanaMintRe = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,48}$`)
)

func isLikelySolanaMint(raw string) bool {
	s := strings.TrimSpace(raw)
	if !solanaMintRe.MatchString(s) {
		return false
	}
	for _, r := range s {
		if r >= 'a' && r <= 'z' {
			return true
		}
	}
	return false
}

func normalizeJournalSymbol(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if isLikelySolanaMint(s) {
		return s
	}
	upper := strings.ToUpper(s)
	upper = strings.TrimSuffix(strings.TrimSuffix(upper, "-USDC"), "/USDC")
	if len(upper) > 48 {
		upper = upper[:48]
	}
	return upper
}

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
	symbol := normalizeJournalSymbol(in.Symbol)
	if symbol == "" || len(symbol) > 48 {
		return JournalEntry{}, errors.New("symbol must be 1-48 characters")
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
	source := strings.ToLower(strings.TrimSpace(in.Source))
	if source == "" {
		source = "replay"
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		symSlug := normalizeSingleTag(symbol)
		if symSlug == "" {
			symSlug = "sym"
		}
		if len(symSlug) > 20 {
			symSlug = symSlug[:20]
		}
		srcSlug := normalizeSingleTag(source)
		if srcSlug == "" {
			srcSlug = "trade"
		}
		id = fmt.Sprintf("%s-%d-%s", srcSlug, now, symSlug)
	}
	if !safeSlugPattern.MatchString(id) {
		return JournalEntry{}, fmt.Errorf("invalid journal entry id %q", id)
	}
	venue := strings.ToLower(strings.TrimSpace(in.Venue))
	if venue == "" {
		if isLikelySolanaMint(symbol) {
			venue = "solana"
		} else {
			venue = "paper"
		}
	}
	stopPx := roundPrice(max(0, finiteFloat(in.StopPrice)))
	targetPx := roundPrice(max(0, finiteFloat(in.TargetPrice)))
	pnlUSD := finiteFloat(in.PnLUSD)
	feeUSD := finiteFloat(in.FeeUSD)
	initialRiskUSD := max(0, finiteFloat(in.InitialRiskUSD))
	if initialRiskUSD <= 0 && finiteFloat(in.RiskUSD) > 0 {
		initialRiskUSD = finiteFloat(in.RiskUSD)
	}
	if initialRiskUSD <= 0 && stopPx > 0 {
		initialRiskUSD = math.Abs(entryPx-stopPx) * qty
	}
	initialRiskUSD = round2(initialRiskUSD)
	pnlR := finiteFloat(in.PnLR)
	if pnlR == 0 && initialRiskUSD > 0 {
		pnlR = pnlUSD / initialRiskUSD
	}
	if initialRiskUSD <= 0 && stopPx <= 0 && in.PnLR == 0 {
		pnlR = 0
	}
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
		ID:             id,
		CycleID:        id,
		Seat:           "USER",
		Source:         source,
		Venue:          venue,
		Symbol:         symbol,
		ScriptID:       source,
		Side:           side,
		Mode:           mode,
		Outcome:        outcome,
		EntryPrice:     roundPrice(entryPx),
		ExitPrice:      roundPrice(finiteFloat(in.ExitPrice)),
		StopPrice:      stopPx,
		TargetPrice:    targetPx,
		Quantity:       roundPrice(qty),
		InitialRiskUSD: initialRiskUSD,
		RiskUSD:        initialRiskUSD,
		FeeUSD:         math.Round(feeUSD*10000) / 10000,
		PnLUSD:         math.Round(pnlUSD*100) / 100,
		PnLR:           round2(pnlR),
		MAEUSD:         math.Round(math.Abs(finiteFloat(in.MAEUSD))*100) / 100,
		MFEUSD:         math.Round(math.Abs(finiteFloat(in.MFEUSD))*100) / 100,
		SetupTag:       normalizeSingleTag(in.SetupTag),
		Tags:           normalizeTags(in.Tags),
		Reason:         strings.TrimSpace(in.Reason),
		Notes:          strings.TrimSpace(in.Notes),
		Lesson:         strings.TrimSpace(in.Lesson),
		Screenshots:    shots,
		CreatedAt:      createdAt,
		ClosedAt:       closedAt,
		UpdatedAt:      now,
	}
	if _, err := s.store.upsertExternalJournal(ctx, entry); err != nil {
		return JournalEntry{}, err
	}
	return entry, nil
}

// ImportJournalCSV parses exchange fill CSVs or lossless journal exports and persists
// idempotent deduplicated entries into desk_journal. Raw open+close fill sequences are
// FIFO-matched into closed round-trips.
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
	nowMs := s.now().UnixMilli()

	var (
		imported int
		skipped  int
		warnings []string
		rawRows  = make([][]string, 0, 64)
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
		if len(rawRows) >= maxJournalImportRows {
			if len(warnings) < 5 {
				warnings = append(warnings, fmt.Sprintf("truncated after %d rows", maxJournalImportRows))
			}
			break
		}
		rawRows = append(rawRows, rec)
	}

	if len(rawRows) == 0 && skipped == 0 {
		return JournalImportResult{}, errors.New("CSV contained no data rows")
	}

	parsedEntries, parseSkipped := parseCSVBatch(colIdx, rawRows, defaultVenue, defaultSetup, defaultTags, nowMs)
	skipped += parseSkipped
	entries := make([]JournalEntry, 0, len(parsedEntries))
	for i, entry := range parsedEntries {
		inserted, uErr := s.store.upsertExternalJournal(ctx, entry)
		if uErr != nil {
			skipped++
			if len(warnings) < 5 {
				warnings = append(warnings, fmt.Sprintf("entry %d: %v", i+1, uErr))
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
	value, _ := csvNumber(raw)
	return value
}

func csvNumber(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		neg = true
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	s = strings.NewReplacer("$", "", ",", "", "%", "", "+", "").Replace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	if neg && v > 0 {
		return -v, true
	}
	return v, true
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

// Preserve generated IDs for older files without scope columns.
func csvScope(idx map[string]int, row []string) string {
	mode := strings.ToLower(colVal(idx, row, "mode"))
	network := strings.ToLower(colVal(idx, row, "network", "cluster"))
	account := colVal(idx, row, "account_id", "accountid", "account", "wallet_id", "walletid")
	if mode == "" && network == "" && account == "" {
		return ""
	}
	return fmt.Sprintf("|%q|%q|%q", mode, network, account)
}

func csvMode(idx map[string]int, row []string) string {
	mode := strings.ToLower(colVal(idx, row, "mode"))
	if mode == "" {
		mode = journalMode(colVal(idx, row, "network", "cluster"))
		if mode == "unknown" {
			return "imported"
		}
	}
	return mode
}

type csvRawFill struct {
	mode        string
	scope       string
	idx         int
	venue       string
	symbol      string
	tsMs        int64
	dirRaw      string
	kind        string // "open_long", "close_long", "open_short", "close_short", "buy", "sell", ""
	px          float64
	qty         float64
	feeUSD      float64
	closedPnL   float64
	hasClosedPn bool
	setup       string
	tags        []string
	notes       string
	row         []string
}

func classifyCSVFillKind(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "open") && strings.Contains(s, "long"):
		return "open_long"
	case strings.Contains(s, "close") && strings.Contains(s, "long"):
		return "close_long"
	case strings.Contains(s, "open") && strings.Contains(s, "short"):
		return "open_short"
	case strings.Contains(s, "close") && strings.Contains(s, "short"):
		return "close_short"
	case s == "buy" || s == "b":
		return "buy"
	case s == "sell" || s == "s" || s == "a":
		return "sell"
	default:
		return ""
	}
}

func parseCSVBatch(idx map[string]int, rows [][]string, defaultVenue, defaultSetup string, defaultTags []string, nowMs int64) ([]JournalEntry, int) {
	// If CSV already has explicit exit prices, outcomes, or closed_at columns, treat as lossless closed-trade rows.
	isLosslessTable := hasAnyKey(idx, "exit_price", "exit", "avg_exit", "outcome", "closed_at", "closedat")
	if !isLosslessTable && hasAnyKey(idx, "dir", "direction", "action", "side") {
		// Group rows by account, network, mode, venue and symbol and check if any symbol contains matching open + close fills.
		fills := make([]csvRawFill, 0, len(rows))
		byKey := map[string][]int{}
		for i, row := range rows {
			symRaw := colVal(idx, row, "symbol", "coin", "ticker", "market", "instrument", "asset")
			if symRaw == "" {
				continue
			}
			sym := normalizeJournalSymbol(symRaw)
			venue := strings.ToLower(colVal(idx, row, "venue", "exchange", "broker"))
			if venue == "" {
				venue = defaultVenue
			}
			dirRaw := colVal(idx, row, "dir", "direction", "action", "side")
			kind := classifyCSVFillKind(dirRaw)
			pnlRaw := colVal(idx, row, "closed_pnl", "closedpnl", "realized_pnl", "net_pnl", "pnl", "pnl_usd")
			setup := normalizeSingleTag(colVal(idx, row, "setup", "setup_tag", "strategy", "script"))
			if setup == "" {
				setup = defaultSetup
			}
			f := csvRawFill{scope: csvScope(idx, row), mode: csvMode(idx, row),
				idx:         i,
				venue:       venue,
				symbol:      sym,
				tsMs:        parseCSVTimestampMillis(colVal(idx, row, "time", "timestamp", "opened_at", "date", "exec_time"), nowMs),
				dirRaw:      dirRaw,
				kind:        kind,
				px:          parseCSVNumber(colVal(idx, row, "px", "price", "entry_price", "entry", "avg_entry")),
				qty:         math.Abs(parseCSVNumber(colVal(idx, row, "sz", "size", "quantity", "qty", "amount"))),
				feeUSD:      math.Abs(parseCSVNumber(colVal(idx, row, "fee", "fee_usd", "commission"))),
				closedPnL:   parseCSVNumber(pnlRaw),
				hasClosedPn: pnlRaw != "" && math.Abs(parseCSVNumber(pnlRaw)) > 1e-9,
				setup:       setup,
				tags:        normalizeTags(append([]string{colVal(idx, row, "tags", "tag")}, defaultTags...)),
				notes:       colVal(idx, row, "notes", "note", "comment", "reason"),
				row:         row,
			}
			key := venue + "|" + sym + f.scope
			byKey[key] = append(byKey[key], len(fills))
			fills = append(fills, f)
		}

		fifoKeys := map[string]bool{}
		for key, indices := range byKey {
			var hasOpenL, hasCloseL, hasOpenS, hasCloseS, hasBuy, hasSell bool
			for _, fi := range indices {
				switch fills[fi].kind {
				case "open_long":
					hasOpenL = true
				case "close_long":
					hasCloseL = true
				case "open_short":
					hasOpenS = true
				case "close_short":
					hasCloseS = true
				case "buy":
					hasBuy = true
				case "sell":
					hasSell = true
				}
			}
			if (hasOpenL && hasCloseL) || (hasOpenS && hasCloseS) || (hasBuy && hasSell) {
				fifoKeys[key] = true
			}
		}

		if len(fifoKeys) > 0 {
			out := make([]JournalEntry, 0, len(rows))
			skipped := 0
			consumed := map[int]bool{}
			for key, indices := range byKey {
				if !fifoKeys[key] {
					continue
				}
				group := make([]csvRawFill, 0, len(indices))
				for _, fi := range indices {
					group = append(group, fills[fi])
					consumed[fills[fi].idx] = true
				}
				sort.SliceStable(group, func(a, b int) bool {
					if group[a].tsMs != group[b].tsMs {
						return group[a].tsMs < group[b].tsMs
					}
					return group[a].idx < group[b].idx
				})
				matched := matchCSVFillsFIFO(group, nowMs)
				out = append(out, matched...)
			}
			for i, row := range rows {
				if consumed[i] {
					continue
				}
				entry, ok := parseCSVTradeRow(idx, row, defaultVenue, defaultSetup, defaultTags, nowMs)
				if !ok {
					skipped++
					continue
				}
				out = append(out, entry)
			}
			return out, skipped
		}
	}

	out := make([]JournalEntry, 0, len(rows))
	skipped := 0
	for _, row := range rows {
		entry, ok := parseCSVTradeRow(idx, row, defaultVenue, defaultSetup, defaultTags, nowMs)
		if !ok {
			skipped++
			continue
		}
		out = append(out, entry)
	}
	return out, skipped
}

func matchCSVFillsFIFO(fills []csvRawFill, nowMs int64) []JournalEntry {
	// Long and short imports can coexist. Accounting tracks quantities and
	// fees while Desk retains annotations alongside the outstanding lots.
	type inventory struct {
		lots  accounting.Lots
		notes []csvRawFill
	}
	var longLots, shortLots inventory
	out := make([]JournalEntry, 0, len(fills)/2)
	add := func(b *inventory, f csvRawFill) {
		n := len(b.lots)
		b.lots.Apply("BUY", f.qty, f.px, f.feeUSD, f.tsMs, false)
		if len(b.lots) > n {
			b.notes = append(b.notes, f)
		}
	}
	consumeLots := func(b *inventory, side string, closeFill csvRawFill) {
		match := b.lots.Apply("SELL", closeFill.qty, closeFill.px, closeFill.feeUSD, closeFill.tsMs, false)
		setup, tags, notes := closeFill.setup, closeFill.tags, closeFill.notes
		for _, f := range b.notes[:match.Touched] {
			if setup == "" {
				setup = f.setup
			}
			if len(tags) == 0 {
				tags = f.tags
			}
			if notes == "" {
				notes = f.notes
			}
		}
		b.notes = b.notes[len(b.notes)-len(b.lots):]
		matchedQty, openTs := match.Quantity, match.OpenedMS
		if matchedQty <= 1e-12 {
			// Unmatched close fill: record standalone.
			entryPx := closeFill.px
			netPnL := closeFill.closedPnL - closeFill.feeUSD
			if !closeFill.hasClosedPn {
				netPnL = -closeFill.feeUSD
			}
			hashInput := fmt.Sprintf("fifo|%s|%s|%d|%s|%.8f|%.8f|%.6f|%.6f", closeFill.venue, closeFill.symbol, closeFill.tsMs, side, entryPx, closeFill.qty, netPnL, closeFill.feeUSD) + closeFill.scope
			sum := sha256.Sum256([]byte(hashInput))
			out = append(out, JournalEntry{
				ID:         "csv_" + hex.EncodeToString(sum[:6]),
				CycleID:    "csv_import",
				Seat:       SeatID("csv"),
				Source:     "csv",
				Venue:      closeFill.venue,
				Symbol:     closeFill.symbol,
				ScriptID:   setup,
				Side:       side,
				Mode:       closeFill.mode,
				Outcome:    classifyClosedOutcome(netPnL),
				Score:      8.0,
				EntryPrice: roundPrice(entryPx),
				ExitPrice:  roundPrice(closeFill.px),
				Quantity:   roundPrice(closeFill.qty),
				FeeUSD:     math.Round(closeFill.feeUSD*10000) / 10000,
				PnLUSD:     round2(netPnL),
				SetupTag:   setup,
				Tags:       tags,
				Reason:     "CSV import",
				Notes:      notes,
				CreatedAt:  closeFill.tsMs,
				ClosedAt:   closeFill.tsMs,
				UpdatedAt:  nowMs,
			})
			return
		}
		avgEntry := match.Entry
		totalFee := match.Fees
		match.Side = side
		grossPnL := match.Gross(closeFill.px)
		if closeFill.hasClosedPn {
			grossPnL = closeFill.closedPnL * (matchedQty / closeFill.qty)
		}
		netPnL := grossPnL - totalFee
		if openTs <= 0 {
			openTs = closeFill.tsMs
		}
		hashInput := fmt.Sprintf("fifo|%s|%s|%d|%d|%s|%.8f|%.8f|%.8f|%.6f", closeFill.venue, closeFill.symbol, openTs, closeFill.tsMs, side, avgEntry, closeFill.px, matchedQty, netPnL) + closeFill.scope
		sum := sha256.Sum256([]byte(hashInput))
		out = append(out, JournalEntry{
			ID:         "csv_" + hex.EncodeToString(sum[:6]),
			CycleID:    "csv_import",
			Seat:       SeatID("csv"),
			Source:     "csv",
			Venue:      closeFill.venue,
			Symbol:     closeFill.symbol,
			ScriptID:   setup,
			Side:       side,
			Mode:       closeFill.mode,
			Outcome:    classifyClosedOutcome(netPnL),
			Score:      8.0,
			EntryPrice: roundPrice(avgEntry),
			ExitPrice:  roundPrice(closeFill.px),
			Quantity:   roundPrice(matchedQty),
			FeeUSD:     math.Round(totalFee*10000) / 10000,
			PnLUSD:     round2(netPnL),
			SetupTag:   setup,
			Tags:       tags,
			Reason:     "CSV FIFO round-trip",
			Notes:      notes,
			CreatedAt:  openTs,
			ClosedAt:   closeFill.tsMs,
			UpdatedAt:  nowMs,
		})
	}

	for _, f := range fills {
		if f.qty <= 0 || f.px <= 0 {
			continue
		}
		switch f.kind {
		case "open_long", "buy":
			add(&longLots, f)
		case "close_long", "sell":
			consumeLots(&longLots, "BUY", f)
		case "open_short":
			add(&shortLots, f)
		case "close_short":
			consumeLots(&shortLots, "SELL", f)
		}
	}
	return out
}

func parseCSVTradeRow(idx map[string]int, row []string, defaultVenue, defaultSetup string, defaultTags []string, nowMs int64) (JournalEntry, bool) {
	symRaw := colVal(idx, row, "symbol", "coin", "ticker", "market", "instrument", "asset")
	if symRaw == "" {
		return JournalEntry{}, false
	}
	sym := normalizeJournalSymbol(symRaw)
	if sym == "" {
		return JournalEntry{}, false
	}
	venue := strings.ToLower(colVal(idx, row, "venue", "exchange", "broker"))
	if venue == "" {
		venue = defaultVenue
	}
	tsMs := parseCSVTimestampMillis(colVal(idx, row, "time", "created_at", "createdat", "timestamp", "opened_at", "date", "exec_time"), nowMs)
	closedRaw := colVal(idx, row, "closed_at", "closedat", "close_time")
	closedAt := int64(0)
	if closedRaw != "" {
		closedAt = parseCSVTimestampMillis(closedRaw, tsMs)
	}
	side := normalizeCSVSide(colVal(idx, row, "dir", "direction", "side", "action"))
	entryPx := parseCSVNumber(colVal(idx, row, "entry_price", "entryprice", "entry", "avg_entry", "px", "price"))
	exitPx := parseCSVNumber(colVal(idx, row, "exit_price", "exitprice", "exit", "avg_exit"))
	stopPx := math.Max(0, parseCSVNumber(colVal(idx, row, "stop_price", "stopprice", "stop", "sl")))
	targetPx := math.Max(0, parseCSVNumber(colVal(idx, row, "target_price", "targetprice", "target", "tp")))
	qty := math.Abs(parseCSVNumber(colVal(idx, row, "quantity", "qty", "size", "sz", "amount")))
	feeText := colVal(idx, row, "fee", "fee_usd", "feeusd", "commission")
	feeUSD, feeKnown := csvNumber(feeText)
	feeUSD = math.Abs(feeUSD)
	pnlUSD := parseCSVNumber(colVal(idx, row, "closed_pnl", "closedpnl", "realized_pnl", "net_pnl", "pnl", "pnl_usd", "pnlusd"))
	initialRiskUSD := math.Abs(parseCSVNumber(colVal(idx, row, "initial_risk_usd", "initialriskusd", "initial_risk", "risk_usd", "riskusd", "risk")))
	if initialRiskUSD <= 0 && stopPx > 0 && entryPx > 0 && qty > 0 {
		initialRiskUSD = math.Abs(entryPx-stopPx) * qty
	}
	initialRiskUSD = round2(initialRiskUSD)
	pnlRRaw := colVal(idx, row, "pnl_r", "pnlr", "r_multiple", "r")
	pnlR := 0.0
	if pnlRRaw != "" {
		pnlR = round2(parseCSVNumber(pnlRRaw))
	} else if initialRiskUSD > 0 {
		pnlR = round2(pnlUSD / initialRiskUSD)
	}
	maeUSD := round2(math.Abs(parseCSVNumber(colVal(idx, row, "mae_usd", "maeusd", "mae"))))
	mfeUSD := round2(math.Abs(parseCSVNumber(colVal(idx, row, "mfe_usd", "mfeusd", "mfe"))))
	setup := normalizeSingleTag(colVal(idx, row, "setup", "setup_tag", "setuptag", "strategy", "script"))
	if setup == "" {
		setup = defaultSetup
	}
	rowTags := normalizeTags(append([]string{colVal(idx, row, "tags", "tag")}, defaultTags...))
	notes := colVal(idx, row, "notes", "note", "comment")
	lesson := colVal(idx, row, "lesson")
	reason := colVal(idx, row, "reason")
	dirNote := colVal(idx, row, "dir", "direction")
	if notes == "" && dirNote != "" {
		notes = dirNote
	}
	if reason == "" {
		reason = "CSV import"
	}
	source := strings.ToLower(colVal(idx, row, "source"))
	if source == "" {
		source = "csv"
	}
	mode := csvMode(idx, row)
	scriptID := colVal(idx, row, "script_id", "scriptid")
	if scriptID == "" {
		scriptID = setup
	}
	outcome := strings.ToUpper(colVal(idx, row, "outcome"))
	if outcome == "" {
		outcome = classifyClosedOutcome(pnlUSD)
	}

	id := strings.TrimSpace(colVal(idx, row, "id"))
	if id == "" || !safeSlugPattern.MatchString(id) {
		hashInput := fmt.Sprintf("%s|%s|%d|%s|%.8f|%.8f|%.6f|%.6f", venue, sym, tsMs, side, entryPx, qty, pnlUSD, feeUSD) + csvScope(idx, row)
		sum := sha256.Sum256([]byte(hashInput))
		id = "csv_" + hex.EncodeToString(sum[:6])
	}

	cycle := "csv_import"
	if source == "polymarket" && (!feeKnown || strings.HasPrefix(reason, "Gross, fees unavailable") || strings.EqualFold(colVal(idx, row, "pnlbasis", "pnl_basis"), "gross")) {
		cycle = polymarketRoundTrip
	}
	return JournalEntry{
		ID:             id,
		CycleID:        cycle,
		Seat:           SeatID("csv"),
		Source:         source,
		Venue:          venue,
		Symbol:         sym,
		ScriptID:       scriptID,
		Side:           side,
		Mode:           mode,
		Outcome:        outcome,
		Score:          8.0,
		EntryPrice:     roundPrice(entryPx),
		ExitPrice:      roundPrice(exitPx),
		StopPrice:      roundPrice(stopPx),
		TargetPrice:    roundPrice(targetPx),
		Quantity:       roundPrice(qty),
		InitialRiskUSD: initialRiskUSD,
		RiskUSD:        initialRiskUSD,
		FeeUSD:         math.Round(feeUSD*10000) / 10000,
		PnLUSD:         round2(pnlUSD),
		PnLR:           pnlR,
		MAEUSD:         maeUSD,
		MFEUSD:         mfeUSD,
		ExpectedAvgR:   pnlR,
		SetupTag:       setup,
		Tags:           rowTags,
		Reason:         reason,
		Notes:          notes,
		Lesson:         lesson,
		CreatedAt:      tsMs,
		ClosedAt:       closedAt,
		UpdatedAt:      nowMs,
	}, true
}
