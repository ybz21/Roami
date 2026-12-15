"""Offline RSI Case Runner UI server serves case endpoints independently of live runtime."""

import httpx

from roami_rsi.entrypoints.offline_server import create_offline_app


async def test_offline_rsi_server_serves_case_api_and_static_ui(tmp_path):
    ui_dir = tmp_path / "dist-rsi"
    ui_dir.mkdir()
    (ui_dir / "rsi.html").write_text("<!doctype html><title>Offline RSI</title>", encoding="utf-8")
    data_root = tmp_path / "data"
    data_root.mkdir()
    app = create_offline_app(data_root, ui_dir=ui_dir, manage_workers=False)

    async with httpx.AsyncClient(
        transport=httpx.ASGITransport(app=app), base_url="http://127.0.0.1:13580"
    ) as client:
        page = await client.get("/")
        assert page.status_code == 200
        assert "Offline RSI" in page.text

        overview = await client.get("/api/agent/improvement")
        assert overview.status_code == 200
        assert "data" in overview.json()

        cases = await client.get("/api/agent/improvement/cases")
        assert cases.status_code == 200
        assert isinstance(cases.json()["data"], list)
        assert len(cases.json()["data"]) > 0

        cycles = await client.get("/api/agent/improvement/cycles")
        assert cycles.status_code == 200
        assert isinstance(cycles.json()["data"]["cycles"], list)
