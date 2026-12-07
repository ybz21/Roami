CREATE TABLE swarm_goal_schedules (
    swarm_id TEXT PRIMARY KEY REFERENCES swarm_groups(id),
    enabled INTEGER NOT NULL DEFAULT 0 CHECK(enabled IN (0,1)),
    timezone TEXT NOT NULL DEFAULT 'Asia/Shanghai',
    pulse_interval_ms INTEGER NOT NULL DEFAULT 900000 CHECK(pulse_interval_ms>=60000 AND pulse_interval_ms<=86400000),
    slots_json TEXT NOT NULL DEFAULT '[]' CHECK(json_valid(slots_json) AND json_type(slots_json)='array'),
    quiet_hours_json TEXT CHECK(quiet_hours_json IS NULL OR (json_valid(quiet_hours_json) AND json_type(quiet_hours_json)='object')),
    config_epoch INTEGER NOT NULL DEFAULT 0 CHECK(config_epoch>=0),
    cursor_ms INTEGER NOT NULL,
    next_due_ms INTEGER,
    next_slot TEXT,
    last_fired_ms INTEGER,
    last_fired_slot TEXT,
    last_outcome TEXT,
    updated_ms INTEGER NOT NULL
);

CREATE INDEX swarm_goal_schedules_due ON swarm_goal_schedules(next_due_ms, swarm_id)
    WHERE enabled=1 AND next_due_ms IS NOT NULL;

CREATE TABLE swarm_schedule_occurrences (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    swarm_id TEXT NOT NULL REFERENCES swarm_groups(id),
    config_epoch INTEGER NOT NULL,
    slot_id TEXT NOT NULL,
    local_date TEXT NOT NULL,
    scheduled_ms INTEGER NOT NULL,
    outcome TEXT NOT NULL,
    job_id TEXT,
    detail_json TEXT NOT NULL DEFAULT '{}' CHECK(json_valid(detail_json) AND json_type(detail_json)='object'),
    created_ms INTEGER NOT NULL,
    UNIQUE(swarm_id, config_epoch, slot_id, local_date)
);

CREATE INDEX swarm_schedule_occurrences_swarm ON swarm_schedule_occurrences(swarm_id, created_ms DESC);
