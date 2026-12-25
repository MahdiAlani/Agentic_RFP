package answers

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The answer library is the workspace's approved answers. When a question
// comes in that means nearly the same as one already answered, the approved
// answer is offered for reuse. It is only ever offered: similar questions can
// need different answers, so a person picks it, and the copy goes through the
// quality checks and approval like any other draft.

const (
	// minSimilarity is how close two questions must be (cosine similarity).
	// Set low enough to catch rewordings; a wrong suggestion costs a glance.
	minSimilarity = 0.6
	// maxMatches is how many suggestions one question gets.
	maxMatches = 3
)

// match is an approved answer that may fit an open question.
type match struct {
	AnswerID       uuid.UUID  `json:"answer_id"` // the open question
	SourceAnswerID uuid.UUID  `json:"source_answer_id"`
	Question       string     `json:"question"`
	AnswerText     string     `json:"answer_text"`
	ProjectName    string     `json:"project_name"`
	Similarity     float64    `json:"similarity"`
	ApprovedAt     *time.Time `json:"approved_at,omitempty"`
	// SourcesChanged: a passage the answer cited was edited or deleted since
	// it was approved, so it may be out of date.
	SourcesChanged bool `json:"sources_changed"`
}

// ListMatches suggests approved answers for a project's open questions.
func (s *service) ListMatches(ctx context.Context, projectID uuid.UUID) ([]match, error) {
	all, err := s.repo.Matches(ctx, projectID, minSimilarity)
	if err != nil {
		return nil, mapDBError(err)
	}
	return topMatches(all), nil
}

// topMatches keeps the best few matches per question, dropping repeats of the
// same text (an answer already reused across several RFPs). Input is ordered
// closest first within each question.
func topMatches(all []match) []match {
	type key struct {
		answer uuid.UUID
		text   string
	}
	seen := map[key]bool{}
	count := map[uuid.UUID]int{}
	top := []match{}
	for _, m := range all {
		k := key{m.AnswerID, m.AnswerText}
		if seen[k] || count[m.AnswerID] == maxMatches {
			continue
		}
		seen[k] = true
		count[m.AnswerID]++
		top = append(top, m)
	}
	return top
}

// ReuseAnswer copies an approved answer and its citations onto a question and
// has the quality checks run on it. It still needs approval.
func (s *service) ReuseAnswer(ctx context.Context, id, sourceID uuid.UUID) (*answer, error) {
	if sourceID == uuid.Nil {
		return nil, fmt.Errorf("%w: source_answer_id is required", ErrInvalidInput)
	}
	if _, err := s.repo.Reuse(ctx, id, sourceID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotReusable
		}
		return nil, mapDBError(err)
	}
	if err := s.queue.EnqueueCheck(ctx, id); err != nil {
		return nil, err
	}
	return s.GetAnswer(ctx, id)
}

// --- storage ---

// usableBy is true when library answer s may be used for question q: approved,
// same workspace, and not drawn from another project's own files.
const usableBy = `s.status = 'approved' AND s.workspace_id = q.workspace_id AND s.id <> q.id
	AND (NOT s.project_only OR s.project_id = q.project_id)`

// Approve marks an answer approved and records what its sources said, so the
// library can tell later whether they changed.
func (r *postgresRepo) Approve(ctx context.Context, id uuid.UUID) (*answer, error) {
	var a *answer
	err := pgx.BeginFunc(ctx, r.db.Pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx,
			`UPDATE answer_citations c SET content_md5 = (
				SELECT md5(ch.content) FROM document_chunks ch
				WHERE ch.document_id = c.document_id AND ch.chunk_index::text = c.chunk_ref)
			 WHERE c.answer_id = $1`, id)
		if err != nil {
			return err
		}
		a, err = scanAnswer(tx.QueryRow(ctx,
			`UPDATE answers SET status = 'approved', approved_at = now(),
				approved_citations = (SELECT count(*) FROM answer_citations WHERE answer_id = $1),
				project_only = EXISTS (
					SELECT 1 FROM answer_citations c JOIN documents d ON d.id = c.document_id
					WHERE c.answer_id = $1 AND d.project_id IS NOT NULL)
			 WHERE id = $1 RETURNING `+answerCols, id))
		return err
	})
	return a, err
}

// Matches pairs each open question in a project with the approved answers
// whose question is similar enough, closest first. The distance is compared
// with <= so that NaN (an all-zero embedding) never matches.
func (r *postgresRepo) Matches(ctx context.Context, projectID uuid.UUID, minSimilarity float64) ([]match, error) {
	rows, err := r.db.Pool.Query(ctx,
		`SELECT q.id, s.id, s.question, s.answer_text, COALESCE(p.name, ''),
			1 - (s.question_embedding <=> q.question_embedding), s.approved_at,
			(SELECT count(*) FROM answer_citations c
			 JOIN document_chunks ch ON ch.document_id = c.document_id AND ch.chunk_index::text = c.chunk_ref
			 WHERE c.answer_id = s.id AND md5(ch.content) = c.content_md5) < s.approved_citations
		 FROM answers q
		 JOIN answers s ON `+usableBy+`
		 LEFT JOIN projects p ON p.id = s.project_id
		 WHERE q.project_id = $1 AND q.status <> 'approved'
			AND s.answer_text IS DISTINCT FROM q.answer_text
			AND (s.question_embedding <=> q.question_embedding) <= 1 - $2::float8
		 ORDER BY q.position, q.id, s.question_embedding <=> q.question_embedding, s.approved_at DESC NULLS LAST`,
		projectID, minSimilarity)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (match, error) {
		var m match
		err := row.Scan(&m.AnswerID, &m.SourceAnswerID, &m.Question, &m.AnswerText,
			&m.ProjectName, &m.Similarity, &m.ApprovedAt, &m.SourcesChanged)
		return m, err
	})
}

// Reuse copies source's text and citations onto answer id. pgx.ErrNoRows means
// the source isn't usable for it, or a worker is still drafting it.
func (r *postgresRepo) Reuse(ctx context.Context, id, sourceID uuid.UUID) (*answer, error) {
	var a *answer
	err := pgx.BeginFunc(ctx, r.db.Pool, func(tx pgx.Tx) error {
		var text string
		err := tx.QueryRow(ctx,
			`SELECT s.answer_text FROM answers q JOIN answers s ON `+usableBy+`
			 WHERE q.id = $1 AND s.id = $2 AND q.status <> 'pending'
			 FOR UPDATE OF q, s`, id, sourceID).Scan(&text)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM answer_citations WHERE answer_id = $1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO answer_citations (answer_id, document_id, chunk_ref, position)
			 SELECT $1, document_id, chunk_ref, position FROM answer_citations WHERE answer_id = $2`,
			id, sourceID); err != nil {
			return err
		}
		// Clear the old checks: they are keyed on the text alone, and the
		// citations changed too.
		a, err = scanAnswer(tx.QueryRow(ctx,
			`UPDATE answers SET answer_text = $2, status = 'done', checks = NULL, checks_text_md5 = NULL
			 WHERE id = $1 RETURNING `+answerCols, id, text))
		return err
	})
	return a, err
}
