from fastapi.testclient import TestClient

from rodi_worker.main import app


def test_health_and_stubs() -> None:
    c = TestClient(app)
    r = c.get("/health")
    assert r.status_code == 200 and r.json()["status"] == "ready"
    r = c.post("/tread/measure", files=[("images", ("a.jpg", b"x", "image/jpeg"))], data={"meta": "{}"})
    assert r.status_code == 200  # L3 router implemented: undecodable image -> null + warning
    z = r.json()["zones"][0]
    assert z["mm"] is None and "cannot decode image" in z["warnings"]
