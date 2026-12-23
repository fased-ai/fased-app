package desk

import (
	"context"
	"time"
)

// Config configures persistent storage for Trade Journal and Lessons.
type Config struct {
	DataDir string
	Now     func() time.Time
}

// Service manages Trade Journal entries and durable trading lessons in SQLite.
type Service struct {
	cfg   Config
	store *store
	now   func() time.Time
}

// NewService opens the SQLite store for Trade Journal and Lessons.
func NewService(cfg Config) (*Service, error) {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	st, err := openStore(cfg.DataDir, nowFn)
	if err != nil {
		return nil, err
	}
	return &Service{
		cfg:   cfg,
		store: st,
		now:   nowFn,
	}, nil
}

// Close closes the underlying SQLite connection.
func (s *Service) Close() error {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.close()
}

// JournalPage is the scoped projection shared by HTTP and agent reads.
func (s *Service) JournalPage(ctx context.Context, filter JournalFilter) (map[string]any, error) {
	rows, err := s.ListJournalFiltered(ctx, filter)
	if err != nil {
		return nil, err
	}
	return map[string]any{"journal": rows, "count": len(rows)}, nil
}

// ListJournalFiltered returns Trade Journal records matching symbol, outcome, source, and tag filters.
func (s *Service) ListJournalFiltered(ctx context.Context, filter JournalFilter) ([]JournalEntry, error) {
	return s.store.listJournal(ctx, filter)
}

// DeleteJournalEntry deletes a journal entry by ID (returns ErrNotFound when missing).
func (s *Service) DeleteJournalEntry(ctx context.Context, id string) error {
	return s.store.deleteJournal(ctx, id)
}

// ListLessons returns durable trading rules/lessons.
func (s *Service) ListLessons(ctx context.Context, limit int) ([]LessonRecord, error) {
	return s.store.listLessons(ctx, limit)
}

// SaveLesson creates or updates a durable trading lesson.
func (s *Service) SaveLesson(ctx context.Context, in LessonInput) (LessonRecord, error) {
	return s.store.saveLesson(ctx, in, s.now().UnixMilli())
}

// DeleteLesson removes a trading lesson by ID.
func (s *Service) DeleteLesson(ctx context.Context, id string) (bool, error) {
	return s.store.deleteLesson(ctx, id)
}

// ListIdeas returns persisted trade ideas / playbook notes filtered by optional status and symbol.
func (s *Service) ListIdeas(ctx context.Context, status, symbol string, limit int) ([]IdeaRecord, error) {
	return s.store.listIdeas(ctx, status, symbol, limit)
}

// SaveIdea creates or updates a structured trade idea note.
func (s *Service) SaveIdea(ctx context.Context, in IdeaInput) (IdeaRecord, error) {
	return s.store.saveIdea(ctx, in, s.now().UnixMilli())
}

// DeleteIdea removes a trade idea by ID.
func (s *Service) DeleteIdea(ctx context.Context, id string) (bool, error) {
	return s.store.deleteIdea(ctx, id)
}
