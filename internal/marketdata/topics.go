package marketdata

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

func joinHIP3TopicSymbol(parts []string) (string, error) {
	if len(parts) == 0 || len(parts) > 2 {
		return "", errors.New("invalid symbol segment in stream topic")
	}
	joined := strings.Join(parts, ":")
	if strings.Count(joined, ":") > 1 {
		return "", errors.New("invalid symbol format in stream topic")
	}
	return NormalizeSymbol(joined)
}

func ParseTopic(trimmed string) (Filter, error) {
	if strings.HasPrefix(trimmed, "allmids:") {
		parts2 := strings.SplitN(trimmed, ":", 2)
		if len(parts2) != 2 || strings.TrimSpace(parts2[1]) == "" {
			return Filter{}, errors.New("allmids topic expects allmids:<venue>")
		}
		v, vErr := NormalizeVenue(parts2[1])
		if vErr != nil || (v != VenueHyperliquid && v != VenueHyperliquidTestnet && v != VenueLighter && v != VenueLighterTestnet && v != VenueBinance) {
			return Filter{}, errors.New("allmids topic supports hyperliquid, hyperliquid_testnet, lighter, lighter_testnet, or binance")
		}
		return Filter{Type: "allmids", Venue: v}, nil
	}
	if strings.HasPrefix(trimmed, "composite:") || strings.HasPrefix(trimmed, "liquidation:") {
		parts2 := strings.SplitN(trimmed, ":", 2)
		if len(parts2) != 2 || strings.TrimSpace(parts2[1]) == "" {
			return Filter{}, errors.New("topic expects <composite|liquidation>:<base>")
		}
		base := NormalizeBaseAsset(parts2[1])
		return Filter{Type: parts2[0], Symbol: base}, nil
	}
	parts := strings.Split(trimmed, ":")
	if len(parts) < 3 {
		return Filter{}, errors.New("invalid topic format")
	}
	kind := parts[0]
	v, err := NormalizeVenue(parts[1])
	if err != nil {
		return Filter{}, err
	}
	switch kind {
	case "candle":
		if len(parts) < 4 || len(parts) > 6 {
			return Filter{}, errors.New("candle topic expects candle:<venue>:<symbol>:<interval>[:style]")
		}
		last := strings.TrimSpace(parts[len(parts)-1])
		if len(parts) >= 5 && last != "" {
			if st, stErr := NormalizeStyle(last); stErr == nil {
				if iv, ivErr := NormalizeInterval(parts[len(parts)-2]); ivErr == nil {
					sym, symErr := joinHIP3TopicSymbol(parts[2 : len(parts)-2])
					if symErr != nil {
						return Filter{}, symErr
					}
					return Filter{Type: "candle", Venue: v, Symbol: sym, Interval: iv, Style: st}, nil
				}
			}
		}
		iv, ivErr := NormalizeInterval(last)
		if ivErr != nil {
			return Filter{}, ivErr
		}
		sym, symErr := joinHIP3TopicSymbol(parts[2 : len(parts)-1])
		if symErr != nil {
			return Filter{}, symErr
		}
		return Filter{Type: "candle", Venue: v, Symbol: sym, Interval: iv, Style: StyleStandard}, nil
	case "footprint":
		if len(parts) < 4 || len(parts) > 5 {
			return Filter{}, errors.New("footprint topic expects footprint:<venue>:<symbol>:<interval>")
		}
		iv, ivErr := NormalizeInterval(parts[len(parts)-1])
		if ivErr != nil {
			return Filter{}, ivErr
		}
		sym, symErr := joinHIP3TopicSymbol(parts[2 : len(parts)-1])
		if symErr != nil {
			return Filter{}, symErr
		}
		return Filter{Type: "footprint", Venue: v, Symbol: sym, Interval: iv}, nil
	case "orderbook", "trade", "heatmap":
		if len(parts) < 3 || len(parts) > 4 {
			return Filter{}, errors.New("topic expects <kind>:<venue>:<symbol>")
		}
		sym, symErr := joinHIP3TopicSymbol(parts[2:])
		if symErr != nil {
			return Filter{}, symErr
		}
		return Filter{Type: kind, Venue: v, Symbol: sym}, nil
	default:
		return Filter{}, errors.New("unsupported stream topic")
	}
}

func ParseStreamTuples(raw string) ([]Filter, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	if len(parts) > 16 {
		return nil, errors.New("subs cannot exceed 16 streams")
	}
	filters := make([]Filter, 0, len(parts))
	for _, entry := range parts {
		fields := strings.Split(strings.TrimSpace(entry), ":")
		if len(fields) < 2 || len(fields) > 4 {
			return nil, fmt.Errorf("invalid subscription tuple %q", entry)
		}
		first := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(fields) == 2 && (first == "liquidation" || first == "composite") {
			sym, err := NormalizeSymbol(fields[1])
			if err != nil {
				return nil, err
			}
			filters = append(filters, Filter{
				Type:   first,
				Symbol: strings.ToUpper(sym),
			})
			continue
		}
		v, err := NormalizeVenue(fields[0])
		if err != nil {
			return nil, err
		}
		sym, err := NormalizeSymbol(fields[1])
		if err != nil {
			return nil, err
		}
		iv := ""
		if len(fields) >= 3 && strings.TrimSpace(fields[2]) != "" {
			iv, err = NormalizeInterval(fields[2])
			if err != nil {
				return nil, err
			}
		}
		st := ""
		if len(fields) == 4 && strings.TrimSpace(fields[3]) != "" {
			st, err = NormalizeStyle(fields[3])
			if err != nil {
				return nil, err
			}
		}
		filters = append(filters, Filter{
			Venue:    v,
			Symbol:   sym,
			Interval: iv,
			Style:    st,
		})
	}
	return filters, nil
}

// Reject ambiguous identity before choosing a provider or starting any work.
func validateRead(q url.Values) error {
	for key, values := range q {
		if len(values) > 1 {
			return fmt.Errorf("duplicate market parameter %s", key)
		}
	}
	return nil
}

func ValidateLiveQuery(q url.Values) error {
	if q.Has("to") {
		return errors.New("live streams do not accept a replay cutoff")
	}
	return validateRead(q)
}

func ParseChartFilters(q url.Values) ([]Filter, error) {
	if err := ValidateLiveQuery(q); err != nil {
		return nil, err
	}
	filters, err := ParseStreamTuples(q.Get("subs"))
	if err != nil {
		return nil, err
	}
	if len(filters) == 0 {
		var f Filter
		for _, field := range []struct {
			name      string
			dst       *string
			normalize func(string) (string, error)
		}{
			{"venue", &f.Venue, NormalizeVenue}, {"symbol", &f.Symbol, NormalizeSymbol}, {"interval", &f.Interval, NormalizeInterval}, {"style", &f.Style, NormalizeStyle},
		} {
			if raw := strings.TrimSpace(q.Get(field.name)); raw != "" {
				*field.dst, err = field.normalize(raw)
				if err != nil {
					return nil, err
				}
			}
		}
		filters = []Filter{f}
	}
	for i := range filters {
		filters[i].Venue = EffectiveVenue(filters[i].Venue, q.Get("network"))
	}
	return filters, nil
}
