from datetime import datetime

import api_analytics.core as core


def setup_function():
    core._requests.clear()
    core._last_posted.clear()
    core._meta.clear()


def test_flush_requeues_batch_after_server_error(monkeypatch):
    api_key = "test-key"
    request_data = {"path": "/"}
    core._requests[api_key] = [request_data]
    core._meta[api_key] = ("FastAPI", 0, "https://example.test")
    core._last_posted[api_key] = datetime.now()

    class Response:
        status_code = 503
        text = "temporarily unavailable"

    monkeypatch.setattr(core.requests, "post", lambda *args, **kwargs: Response())

    core.flush()

    assert core._requests[api_key] == [request_data]


def _fill(monkeypatch, count, statuses):
    """Buffer `count` requests and answer uploads with `statuses` in turn."""
    core._requests["k"] = [{"id": i} for i in range(count)]
    core._meta["k"] = ("FastAPI", 0, "https://example.test")
    core._last_posted["k"] = datetime.now()
    posts = []

    def post(url, json, timeout):
        class Response:
            status_code = statuses[len(posts)]
            text = ""

        posts.append([request["id"] for request in json["requests"]])
        return Response()

    monkeypatch.setattr(core.requests, "post", post)
    return posts


def test_flush_splits_large_uploads(monkeypatch):
    posts = _fill(monkeypatch, 4500, [201, 201, 201])
    core.flush()
    assert [len(post) for post in posts] == [2000, 2000, 500]
    assert sum(posts, []) == list(range(4500))
    assert core._requests["k"] == []


def test_flush_stops_at_first_temporary_failure(monkeypatch):
    posts = _fill(monkeypatch, 4500, [201, 429])
    core.flush()
    assert len(posts) == 2
    assert [request["id"] for request in core._requests["k"]] == list(range(2000, 4500))


def test_flush_drops_rejected_batch(monkeypatch):
    _fill(monkeypatch, 1, [401])
    core.flush()
    assert core._requests["k"] == []


def test_buffer_is_bounded(monkeypatch):
    monkeypatch.setattr(core, "_ensure_flusher", lambda: None)
    _fill(monkeypatch, core.MAX_BUFFERED, [503])
    core.log_request("k", {"id": -1}, "FastAPI", 0, "https://example.test")
    assert len(core._requests["k"]) == core.MAX_BUFFERED
