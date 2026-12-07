ALTER TABLE swarm_posts ADD COLUMN private_member_id TEXT REFERENCES swarm_members(id);
ALTER TABLE swarm_posts ADD COLUMN private_work_id TEXT;
ALTER TABLE swarm_posts ADD COLUMN private_task_revision INTEGER;

CREATE INDEX swarm_posts_member_messages ON swarm_posts(swarm_id, private_member_id, id)
WHERE private_member_id IS NOT NULL;
