CREATE TABLE swarm_member_health (
 member_id TEXT PRIMARY KEY NOT NULL REFERENCES swarm_members(id),
 consecutive_failures INTEGER NOT NULL DEFAULT 0 CHECK(consecutive_failures>=0),
 idle_rounds INTEGER NOT NULL DEFAULT 0 CHECK(idle_rounds>=0),
 last_progress_ms INTEGER NOT NULL,
 idle_since_ms INTEGER,
 idle_window_ms INTEGER NOT NULL DEFAULT 604800000 CHECK(idle_window_ms>0),
 restored_after_round_id INTEGER NOT NULL DEFAULT 0,
 suggested_event_id INTEGER REFERENCES events(id),
 suggestion_reason TEXT CHECK(suggestion_reason IN ('consecutive_failures','idle')),
 rollover_generations INTEGER NOT NULL DEFAULT 0 CHECK(rollover_generations>=0),
 CHECK((suggested_event_id IS NULL)=(suggestion_reason IS NULL))
);

INSERT INTO swarm_member_health(member_id,last_progress_ms)
SELECT id,created_ms FROM swarm_members;

CREATE TRIGGER swarm_member_health_insert AFTER INSERT ON swarm_members BEGIN
 INSERT INTO swarm_member_health(member_id,last_progress_ms) VALUES(NEW.id,NEW.created_ms);
END;

CREATE INDEX swarm_member_work_member ON swarm_member_work(member_id);
