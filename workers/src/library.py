"""Answer library: embeds questions so approved answers can be found again.

The API matches a project's questions against the workspace's approved answers
by comparing these embeddings (backend/internal/answers/library.go).
"""

import logging
import re

from src.db import get_connection, to_vector
from src.llm import embed_texts

log = logging.getLogger("library")

# Most questions embedded in one go, so one job can't stall its worker.
MAX_QUESTIONS = 500

# "3.1.2 Describe..." or "4) Describe...": where a question sat in one RFP says
# nothing about its meaning in the next.
_SECTION_NUMBER = re.compile(r"^\s*(?:(?:\d+\.)+\d*\)?|\d+\))\s+")


def normalize(question: str) -> str:
    return _SECTION_NUMBER.sub("", question).strip() or question


def embed_questions(workspace_id) -> None:
    """Embed every question in the workspace that has no embedding yet.

    Covers the whole workspace, not just new questions, so answers approved
    before the library existed (or while embedding was failing) become
    findable. Never raises: matching is a suggestion, so drafting and
    extraction carry on without it.
    """
    try:
        with get_connection() as conn:
            rows = conn.execute(
                """
                SELECT id, question FROM answers
                WHERE workspace_id = %s AND question_embedding IS NULL
                ORDER BY created_at DESC
                LIMIT %s
                """,
                (workspace_id, MAX_QUESTIONS),
            ).fetchall()
        if not rows:
            return

        vectors = embed_texts([normalize(question) for _, question in rows])
        with get_connection() as conn:
            conn.execute(
                """
                UPDATE answers a SET question_embedding = v.embedding::vector
                FROM unnest(%s::uuid[], %s::text[]) AS v(id, embedding)
                WHERE a.id = v.id
                """,
                ([str(answer_id) for answer_id, _ in rows], [to_vector(v) for v in vectors]),
            )
        log.info("embedded %d questions of workspace %s", len(rows), workspace_id)
    except Exception:
        log.exception("failed to embed questions of workspace %s", workspace_id)
