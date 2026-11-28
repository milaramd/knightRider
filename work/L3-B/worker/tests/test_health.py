from fastapi.testclient import TestClient

from rodi_worker.main import app


def test_health_and_stubs() -> None:
    c = TestClient(app)
    r = c.get("/health")
    assert r.status_code == 200 and r.json()["status"] == "ready"
    # L3 option B is implemented: a non-image gives a null reading, not a crash.
    r = c.post("/tread/measure", files=[("images", ("a.jpg", b"x", "image/jpeg"))], data={"meta": "{}"})
    assert r.status_code == 200 and r.json()["zones"][0]["mm"] is None
    r = c.post("/tread/measure", files=[("images", ("a.jpg", b"x", "image/jpeg"))], data={"meta": '{"method":"aruco_gauge"}'})
    assert r.status_code == 501
