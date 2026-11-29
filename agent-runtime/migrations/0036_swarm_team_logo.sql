ALTER TABLE swarm_groups ADD COLUMN logo TEXT NOT NULL DEFAULT 'initial'
    CHECK (logo IN ('initial', 'swarm', 'broadcast', 'target'));
