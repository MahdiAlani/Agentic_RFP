package answers

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type libraryRepo struct {
	fakeRepo
	reuseErr error
	reused   [2]uuid.UUID
}

func (f *libraryRepo) Reuse(_ context.Context, id, sourceID uuid.UUID) (*answer, error) {
	f.reused = [2]uuid.UUID{id, sourceID}
	return &answer{ID: id}, f.reuseErr
}

func (f *libraryRepo) CitationsByAnswer(context.Context, uuid.UUID) ([]citation, error) {
	return []citation{{FileName: "security.md", Position: 1}}, nil
}

func TestTopMatches(t *testing.T) {
	q1, q2 := uuid.New(), uuid.New()
	got := topMatches([]match{
		{AnswerID: q1, AnswerText: "a", Similarity: 0.99},
		{AnswerID: q1, AnswerText: "a", Similarity: 0.98}, // same text from another RFP
		{AnswerID: q1, AnswerText: "b", Similarity: 0.9},
		{AnswerID: q1, AnswerText: "c", Similarity: 0.8},
		{AnswerID: q1, AnswerText: "d", Similarity: 0.7}, // over the limit
		{AnswerID: q2, AnswerText: "a", Similarity: 0.9},
	})
	texts := ""
	for _, m := range got {
		texts += m.AnswerText
	}
	if texts != "abca" || got[0].Similarity != 0.99 || got[3].AnswerID != q2 {
		t.Fatalf("topMatches = %+v", got)
	}
	if topMatches(nil) == nil {
		t.Fatal("no matches should encode as [], not null")
	}
}

func TestReuseAnswer(t *testing.T) {
	ctx, id, source := context.Background(), uuid.New(), uuid.New()

	repo, jobs := &libraryRepo{fakeRepo: fakeRepo{byID: &answer{ID: id}}}, &fakeJobs{}
	got, err := NewService(repo, jobs).ReuseAnswer(ctx, id, source)
	if err != nil || repo.reused != [2]uuid.UUID{id, source} {
		t.Fatalf("reused %v, err %v", repo.reused, err)
	}
	if len(jobs.checked) != 1 || jobs.checked[0] != id {
		t.Fatalf("checks queued for %v, want the reused answer", jobs.checked)
	}
	if len(got.Citations) != 1 {
		t.Fatalf("citations = %+v, want the copied one", got.Citations)
	}

	repo, jobs = &libraryRepo{reuseErr: pgx.ErrNoRows}, &fakeJobs{}
	if _, err := NewService(repo, jobs).ReuseAnswer(ctx, id, source); !errors.Is(err, ErrNotReusable) || len(jobs.checked) != 0 {
		t.Fatalf("unusable source: err = %v, checks = %v", err, jobs.checked)
	}
	if _, err := NewService(repo, jobs).ReuseAnswer(ctx, id, uuid.Nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("no source: err = %v", err)
	}
}
