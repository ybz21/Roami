from roami_okr.command_paths import PROJECT_COMMAND_PATHS


def test_retired_publication_commands_are_not_registered():
    assert not [name for name in PROJECT_COMMAND_PATHS if name.startswith("swarm_publication_")]
