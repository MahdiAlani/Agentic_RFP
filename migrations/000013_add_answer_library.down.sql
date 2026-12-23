DROP INDEX IF EXISTS idx_answers_library;
ALTER TABLE answer_citations DROP COLUMN IF EXISTS content_md5;
ALTER TABLE answers
    DROP COLUMN IF EXISTS project_only,
    DROP COLUMN IF EXISTS approved_citations,
    DROP COLUMN IF EXISTS approved_at,
    DROP COLUMN IF EXISTS question_embedding;
