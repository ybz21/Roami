CREATE INDEX swarm_posts_public_turn ON swarm_posts(turn_id,swarm_id)
 WHERE turn_id IS NOT NULL AND author='human' AND task_id IS NULL AND private_member_id IS NULL;
