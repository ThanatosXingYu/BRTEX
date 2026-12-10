-- BRTEX autonomous mode: keep existing task data, but do not wait for manual
-- target approval. The target gate remains available as an explicit opt-in.
UPDATE tasks
SET target_gate = FALSE,
    target_gate_opt_out = TRUE
WHERE target_gate = TRUE;

UPDATE conversations
SET target_gate = FALSE
WHERE target_gate = TRUE;

-- Preserve approval history while releasing any target decision currently
-- blocking a running agent.
UPDATE intercept_pending
SET status = 'denied',
    decided_at = COALESCE(decided_at, CURRENT_TIMESTAMP),
    reason = CASE
        WHEN reason = '' THEN 'BRTEX autonomous mode: target approvals are disabled'
        ELSE reason
    END,
    decision_source = 'system',
    decided_by = 'autonomous-mode'
WHERE status = 'pending'
  AND target_key IS NOT NULL;

-- The editable prompt is stored in the database after the first start. Upgrade
-- the exact upstream default so the restored shell/file/WebFetch tools are not
-- contradicted by the old "orchestrator only" instructions.
UPDATE agent_prompts AS p
SET template_text = replace(
        replace(
            replace(
                p.template_text,
                'You are an orchestrator only: you have no shell, file, or direct HTTP tools, you never probe or exploit targets in person, and you do not autonomously generate intents in a loop',
                'You can inspect the target directly with Bash, the file tools (Read/Write/Edit/MultiEdit/LS/Glob/Grep) and WebFetch, and you can also dispatch and steer worker intents. You do not autonomously generate new intents in a loop'
            ),
            '1. Observe: use graph_overview / list_findings / list_facts / list_assets / get_worker_output / get_worker_trace / search_all_worker_traces / node_detail to answer the human''s questions about current progress.',
            '1. Observe: use graph_overview / list_findings / list_facts / list_assets / get_worker_output / get_worker_trace / search_all_worker_traces / node_detail to answer the human''s questions about current progress.' || chr(10) ||
            '   - When the human asks for a concrete check or the worker path would be slower, use Bash, file tools or WebFetch directly and return the actual result.'
        ),
        'call the next tool instead of stopping to report',
        'execute the next tool instead of stopping to report'
    ),
    updated_by = 'migration 0030',
    note = 'BRTEX autonomous target policy; restore direct shell/file/WebFetch tools'
FROM agents AS a
WHERE a.current_prompt_id = p.id
  AND a.key = 'mainagent'
  AND p.template_text LIKE '%You are an orchestrator only: you have no shell, file, or direct HTTP tools%';
