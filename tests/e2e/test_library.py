"""The answer library: approved answers offered for similar questions.

Needs the workers (they embed the questions) but no OpenAI key.
"""

import pytest

from conftest import wait_for

DOC = "Corvane encrypts all customer data at rest with AES-256 and rotates encryption keys every 90 days."
QUESTION = "How does Corvane encrypt customer data at rest?"
REWORDED = "2.4 How does Corvane encrypt all customer data at rest?"


@pytest.fixture
def library(client):
    """A workspace with a document, and helpers to draft and approve in it."""
    ws = client.workspace()

    class Library:
        def upload(self, text=DOC, project=None):
            doc = client.upload(ws["id"], "security.txt", text, project_id=project)
            assert wait_for(lambda: client.get(f"/documents/{doc['id']}").json()["status"] == "embedded", timeout=60)
            return doc["id"]

        def project(self, name="RFP"):
            return client.project(ws["id"], name)["id"]

        def ask(self, project, question):
            """Add a question and wait until it is drafted and checked."""
            aid = client.post("/answers", {"workspace_id": ws["id"], "project_id": project, "question": question}).json()["id"]
            return self.settled(aid)

        def settled(self, aid):
            got = wait_for(lambda: (a := client.get(f"/answers/{aid}").json())["checks_current"] and a, timeout=60, interval=0.5)
            assert got, "the answer was never drafted and checked"
            return got

        def approve(self, aid):
            r = client.post(f"/answers/{aid}/approve")
            assert r.status == 200, r.text

        def matches(self, project):
            r = client.get(f"/projects/{project}/answers/matches")
            assert r.status == 200, r.text
            return r.json()

        def edit(self, aid, text):
            assert client.patch(f"/answers/{aid}", {"answer_text": text}).status == 200

        def reuse(self, aid, source):
            return client.post(f"/answers/{aid}/reuse", {"source_answer_id": source})

    return Library()


def test_approved_answer_is_offered_and_reused(library):
    library.upload()
    old, new = library.project("Ashford"), library.project("Brookfield")
    source = library.ask(old, QUESTION)
    assert source["citations"], "the draft should cite the document"

    target = library.ask(new, REWORDED)
    library.edit(target["id"], "A weaker draft.")
    assert library.matches(new) == []  # nothing is offered until it's approved
    assert library.reuse(target["id"], source["id"]).status == 409

    library.approve(source["id"])
    unrelated = library.ask(new, "List three referenceable municipal clients.")
    (match,) = library.matches(new)
    assert match["answer_id"] == target["id"] != unrelated["id"]
    assert match["source_answer_id"] == source["id"]
    assert match["project_name"] == "Ashford" and match["sources_changed"] is False
    assert 0.6 <= match["similarity"] < 1

    r = library.reuse(target["id"], source["id"])
    assert r.status == 200, r.text
    got = r.json()
    assert got["status"] == "done", "a reused answer still needs approval"
    assert got["answer_text"] == source["answer_text"]
    assert got["citations"] == source["citations"]
    assert library.matches(new) == []  # already using it

    library.settled(target["id"])
    library.approve(target["id"])


def test_deleted_source_is_flagged_and_blocks_approval(library, client):
    doc = library.upload()
    old, new = library.project(), library.project()
    source = library.ask(old, QUESTION)
    library.approve(source["id"])
    target = library.ask(new, REWORDED)
    library.edit(target["id"], "A weaker draft.")

    assert client.delete(f"/documents/{doc}").status == 204
    (match,) = library.matches(new)
    assert match["sources_changed"] is True

    # It can still be reused, but its citations are gone, so the checks object.
    assert library.reuse(target["id"], source["id"]).status == 200
    library.settled(target["id"])
    assert client.post(f"/answers/{target['id']}/approve").status == 422


def test_edited_answer_leaves_the_library(library):
    library.upload()
    old, new = library.project(), library.project()
    source = library.ask(old, QUESTION)
    library.approve(source["id"])
    target = library.ask(new, REWORDED)
    library.edit(target["id"], "A weaker draft.")
    assert len(library.matches(new)) == 1
    library.edit(source["id"], "Changed after sign-off.")
    assert library.matches(new) == []


def test_answer_from_a_projects_own_files_stays_there(library, client):
    old, new = library.project(), library.project()
    doc = library.upload(project=old)
    source = library.ask(old, QUESTION)
    assert source["citations"]
    library.approve(source["id"])
    target = library.ask(new, REWORDED)
    again = library.ask(old, REWORDED)
    library.edit(again["id"], "A weaker draft.")

    def check():
        assert library.matches(new) == []
        assert library.reuse(target["id"], source["id"]).status == 409
        assert [m["answer_id"] for m in library.matches(old)] == [again["id"]]

    check()
    # Still private once the file, and the citation that showed it, is gone.
    assert client.delete(f"/documents/{doc}").status == 204
    check()
