CREATE TABLE workspace_reservations (
 directory_digest TEXT PRIMARY KEY NOT NULL,
 holder_kind TEXT NOT NULL,
 holder_id TEXT NOT NULL,
 conversation_id TEXT,
 lease_until_ms INTEGER NOT NULL,
 fence_token TEXT NOT NULL UNIQUE
);
CREATE INDEX workspace_reservations_expiry ON workspace_reservations(lease_until_ms);

CREATE TABLE swarm_recovery_attempts (
 id INTEGER PRIMARY KEY,
 swarm_id TEXT NOT NULL REFERENCES swarm_groups(id),
 fence_token TEXT NOT NULL,
 step TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('ok','blocked')),
 detail_json TEXT NOT NULL CHECK(json_valid(detail_json) AND json_type(detail_json)='object'),
 created_ms INTEGER NOT NULL
);
CREATE INDEX swarm_recovery_attempts_team ON swarm_recovery_attempts(swarm_id,id DESC);
CREATE INDEX swarm_recovery_attempts_fence ON swarm_recovery_attempts(swarm_id,fence_token,id);
