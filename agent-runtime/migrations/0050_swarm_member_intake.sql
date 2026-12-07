ALTER TABLE swarm_members ADD COLUMN intake_paused INTEGER NOT NULL DEFAULT 0
CHECK(intake_paused IN (0, 1));
