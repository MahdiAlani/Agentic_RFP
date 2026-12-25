import pytest

from src import extract_worker, generate_worker, library


@pytest.mark.parametrize("question, expected", [
    ("3.1.2 Describe encryption.", "Describe encryption."),
    ("4) Describe encryption.", "Describe encryption."),
    ("2. Describe encryption.", "Describe encryption."),
    ("24 hour support available?", "24 hour support available?"),
    ("Describe encryption.", "Describe encryption."),
    ("3.1", "3.1"),
])
def test_normalize_drops_only_section_numbers(question, expected):
    assert library.normalize(question) == expected


def test_embeds_questions_that_have_no_embedding(monkeypatch, fake_conn, use_conn):
    conn = use_conn(library, fake_conn({"SELECT id, question": [("a1", "1.1 SSO?"), ("a2", "Uptime?")]}))
    seen = []
    monkeypatch.setattr(library, "embed_texts", lambda texts: seen.extend(texts) or [[1.0], [2.0]])
    library.embed_questions("ws-1")

    assert seen == ["SSO?", "Uptime?"]
    assert conn.statements("SET question_embedding") == [(["a1", "a2"], ["[1.0]", "[2.0]"])]


def test_nothing_missing_makes_no_model_call(monkeypatch, fake_conn, use_conn):
    use_conn(library, fake_conn())
    monkeypatch.setattr(library, "embed_texts", lambda texts: pytest.fail("should not embed"))
    library.embed_questions("ws-1")


def test_embedding_failure_does_not_propagate(monkeypatch, fake_conn, use_conn):
    conn = use_conn(library, fake_conn({"SELECT id, question": [("a1", "SSO?")]}))
    monkeypatch.setattr(library, "embed_texts", lambda texts: (_ for _ in ()).throw(RuntimeError("429")))
    library.embed_questions("ws-1")
    assert conn.statements("SET question_embedding") == []


def test_extraction_embeds_the_new_questions(monkeypatch, fake_conn, use_conn):
    use_conn(extract_worker, fake_conn({"FROM documents": [("key", "rfp.txt")]}))
    monkeypatch.setattr(extract_worker, "get_object_bytes", lambda key: b"1. What?")
    monkeypatch.setattr(extract_worker, "chat", lambda messages, temperature: '["1. What?"]')
    embedded = []
    monkeypatch.setattr(extract_worker, "embed_questions", embedded.append)
    extract_worker.handle_extract({"document_id": "d", "project_id": "p", "workspace_id": "ws-1"})
    assert embedded == ["ws-1"]


def test_drafting_embeds_a_hand_added_question(monkeypatch, fake_conn, use_conn):
    use_conn(generate_worker, fake_conn({"SELECT project_id FROM answers": [("p",)]}))
    monkeypatch.setattr(generate_worker, "search", lambda *a, **k: [])
    monkeypatch.setattr(generate_worker, "chat", lambda messages: "Reply.")
    embedded = []
    monkeypatch.setattr(generate_worker, "embed_questions", embedded.append)
    generate_worker.handle_generate({"answer_id": "a", "workspace_id": "ws-1", "question": "Q?"})
    assert embedded == ["ws-1"]
