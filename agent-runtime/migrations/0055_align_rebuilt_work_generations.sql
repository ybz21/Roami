-- Realign stopped work items whose member generation advanced during preflight auto-rebuild.
UPDATE swarm_work_items
SET execution_generation = (
    SELECT m.execution_generation
    FROM swarm_members m
    WHERE m.current_work_id = swarm_work_items.id
      AND m.swarm_id = swarm_work_items.swarm_id
      AND m.retired_ms IS NULL
)
WHERE EXISTS (
    SELECT 1
    FROM swarm_members m
    JOIN swarm_member_provider_generations p
      ON p.member_id = m.id
     AND p.swarm_id = m.swarm_id
     AND p.generation = m.execution_generation
     AND p.executor = m.executor
     AND p.model IS m.model
    LEFT JOIN tasks t ON t.id = swarm_work_items.task_id
    WHERE m.current_work_id = swarm_work_items.id
      AND m.swarm_id = swarm_work_items.swarm_id
      AND m.retired_ms IS NULL
      AND swarm_work_items.executor = m.executor
      AND swarm_work_items.model IS m.model
      AND swarm_work_items.execution_generation < m.execution_generation
      AND (t.id IS NULL OR t.state NOT IN ('queued', 'preparing', 'running', 'cancelling'))
);
