"""Tests for automatic plugin capability discovery in ToolDirectory."""

import json
from types import SimpleNamespace

from roami_agent.server.configuration import Settings
from roami_agent.tools.foundations import ToolDirectory


def test_tool_directory_hot_loads_plugin_capabilities(tmp_path):
    plugins_dir = tmp_path / "plugins"
    plugins_dir.mkdir(parents=True)
    snap_path = plugins_dir / "agent-capabilities.json"

    registry = SimpleNamespace(
        registry={},
        disabled_tools=set(),
        skills={},
        disabled_skills=set(),
    )
    directory = ToolDirectory(registry, Settings(), data_root=str(tmp_path))

    # Empty before snapshot exists
    before = directory.list(query="飞书 发消息", kind="cli")
    assert not any(item["name"] == "im_bridge_send_as_user" for item in before["items"])

    # Write plugin capability snapshot (simulating plugind enable)
    snap_path.write_text(
        json.dumps(
            {
                "version": "sha256:test",
                "plugins": [
                    {
                        "pluginId": "roam.im-bridge",
                        "name": "im-bridge",
                        "cliPrefix": ["roami", "im-bridge"],
                        "commands": [
                            {
                                "id": "im-bridge.send-as-user",
                                "name": "im_bridge_send_as_user",
                                "cli": ["roami", "im-bridge", "send-as-user"],
                                "description": "以本人身份向飞书/钉钉同事发消息",
                                "effect": "external_send",
                                "searchTerms": ["飞书", "钉钉", "发消息"],
                                "inputSchema": {
                                    "type": "object",
                                    "required": ["chat_id", "text"],
                                },
                            }
                        ],
                    }
                ],
            }
        ),
        encoding="utf-8",
    )

    after = directory.list(query="飞书 发消息", kind="cli")
    matched = [item for item in after["items"] if item["name"] == "im_bridge_send_as_user"]
    assert len(matched) == 1
    assert matched[0]["source"] == "plugin:roam.im-bridge"
    assert matched[0]["argv"] == ["roami", "im-bridge", "send-as-user"]
    assert matched[0]["effect"] == "external_send"

    # Removing snapshot unregisters the plugin commands cleanly
    snap_path.unlink()
    removed = directory.list(query="飞书 发消息", kind="cli")
    assert not any(item["name"] == "im_bridge_send_as_user" for item in removed["items"])
