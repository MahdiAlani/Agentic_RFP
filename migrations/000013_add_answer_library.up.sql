-- The answer library: approved answers, offered again when a similar question
-- comes up in the same workspace.
ALTER TABLE answers
    -- Meaning of the question, for matching. Workers fill it in.
    ADD COLUMN IF NOT EXISTS question_embedding vector(1536),
    ADD COLUMN IF NOT EXISTS approved_at TIMESTAMPTZ,
    -- How many sources the answer had when approved. Deleting a document
    -- deletes its citations, so fewer now means a source is gone.
    ADD COLUMN IF NOT EXISTS approved_citations INT NOT NULL DEFAULT 0,
    -- Approved from a project's own files, so never offered to other projects.
    ADD COLUMN IF NOT EXISTS project_only BOOLEAN NOT NULL DEFAULT false;

-- md5 of the cited passage when the answer was approved.
ALTER TABLE answer_citations ADD COLUMN IF NOT EXISTS content_md5 TEXT;

-- Matching scans a workspace's approved answers exactly rather than through an
-- HNSW index: there are few of them, and an approximate index filtered by
-- workspace can miss rows.
CREATE INDEX IF NOT EXISTS idx_answers_library ON answers (workspace_id) WHERE status = 'approved';

-- Answers approved before the library existed join it with their current sources.
UPDATE answer_citations c SET content_md5 = md5(ch.content)
FROM answers a, document_chunks ch
WHERE a.id = c.answer_id AND a.status = 'approved'
  AND ch.document_id = c.document_id AND ch.chunk_index::text = c.chunk_ref;

UPDATE answers a SET
    approved_citations = (SELECT count(*) FROM answer_citations c WHERE c.answer_id = a.id),
    project_only = EXISTS (
        SELECT 1 FROM answer_citations c JOIN documents d ON d.id = c.document_id
        WHERE c.answer_id = a.id AND d.project_id IS NOT NULL)
WHERE a.status = 'approved';
