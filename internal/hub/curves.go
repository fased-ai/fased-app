package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type InstalledWENCurve struct {
	HubPackageID    string    `json:"hubPackageId"`
	Name            string    `json:"name"`
	Preset          string    `json:"preset,omitempty"`
	Regime          string    `json:"regime,omitempty"`
	Version         string    `json:"version,omitempty"`
	AuthorPubKeyHex string    `json:"authorPubKeyHex,omitempty"`
	Weights         []float64 `json:"weights"`
}

func parseCurve(raw []byte) (InstalledWENCurve, error) {
	var curve InstalledWENCurve
	if err := json.Unmarshal(raw, &curve); err != nil {
		return curve, fmt.Errorf("wen_curve JSON verification failed: %w", err)
	}
	if len(curve.Weights) != 5 {
		return curve, errors.New("wen_curve payload requires exactly 5 bucket weights")
	}
	var sum float64
	for _, w := range curve.Weights {
		if w < 0 || w > 100 {
			return curve, errors.New("wen_curve weights must be 0..100")
		}
		sum += w
	}
	if sum < 99.5 || sum > 100.5 {
		return curve, errors.New("wen_curve weights must sum to 100")
	}
	return curve, nil
}

// Preserve the existing file location and opaque fields on other installed curves.
func (s *store) readCurves() (map[string]json.RawMessage, string, error) {
	path := filepath.Join(filepath.Dir(s.dir), "wen-hub-curves.json")
	data, err := os.ReadFile(path)
	records := map[string]json.RawMessage{}
	if errors.Is(err, os.ErrNotExist) {
		return records, path, nil
	}
	if err != nil {
		return nil, path, err
	}
	if err = json.Unmarshal(data, &records); err != nil || records == nil {
		return nil, path, errors.New("invalid installed curve store")
	}
	return records, path, nil
}

func (s *Service) InstalledWENCurves() ([]InstalledWENCurve, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	records, _, err := s.store.readCurves()
	if err != nil {
		return nil, err
	}
	curves := make([]InstalledWENCurve, 0, len(records))
	for id, raw := range records {
		curve, err := parseCurve(raw)
		if err != nil {
			return nil, fmt.Errorf("installed curve %s: %w", id, err)
		}
		curve.HubPackageID = id
		if strings.TrimSpace(curve.Name) == "" {
			curve.Name = id
		}
		curves = append(curves, curve)
	}
	sort.Slice(curves, func(i, j int) bool { return curves[i].HubPackageID < curves[j].HubPackageID })
	return curves, nil
}

// SaveWENCurve persists the verified package selected by the install request.
func (s *Service) SaveWENCurve(pkg Package) error {
	if pkg.Kind != KindWENCurve || pkg.ID == "" || !pkg.Verified {
		return ErrSignatureInvalid
	}
	curve, err := parseCurve([]byte(pkg.Payload))
	if err != nil {
		return err
	}
	curve.HubPackageID = pkg.ID
	curve.Version = pkg.Version
	curve.AuthorPubKeyHex = pkg.AuthorPubKeyHex
	if strings.TrimSpace(curve.Name) == "" {
		curve.Name = pkg.Name
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	records, path, err := s.store.readCurves()
	if err != nil {
		return err
	}
	records[pkg.ID], err = json.Marshal(curve)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".wen-hub-curves-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(records)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}
