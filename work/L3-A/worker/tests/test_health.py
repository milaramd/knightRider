from fastapi.testclient import TestClient

from rodi_worker.main import app


def test_health_and_stubs() -> None:
    c = TestClient(app)
    r = c.get("/health")
    assert r.status_code == 200 and r.json()["status"] == "ready"
    # L3-A implemented: an undecodable image yields a null reading with a warning, not a 501
    r = c.post("/tread/measure", files=[("images", ("a.jpg", b"x", "image/jpeg"))], data={"meta": "{}"})
    assert r.status_code == 200 and r.json()["zones"][0]["mm"] is None
