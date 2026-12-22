package core

import (
	"context"
	"encoding/json"

	"github.com/fased-ai/fased-app/internal/quantlab"
)

func (s *Store) newsStudy(ctx context.Context, req quantlab.NewsStudyQuery) (quantlab.NewsEventStudyReport, error) {
	ql, err := s.quantLabService()
	if err != nil {
		return quantlab.NewsEventStudyReport{}, err
	}
	return ql.StudyStories(ctx, req, s.worldIntelService)
}

func toolRunNewsEventStudy(ctx context.Context, s *Store, _ string, rawArgs json.RawMessage) (any, error) {
	var args quantlab.NewsStudyQuery
	if err := decodeToolArgs(rawArgs, &args); err != nil {
		return nil, err
	}
	return s.newsStudy(ctx, args)
}
