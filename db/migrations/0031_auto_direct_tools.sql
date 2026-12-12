-- Restore Auto's original direct shell/file/HTTP execution ability while
-- keeping its task orchestration and platform-management tools.
UPDATE agent_prompts AS p
SET template_text = replace(
        replace(
            replace(
                p.template_text,
                'You are **Auto**, the operations and dispatch orchestrator of this penetration testing platform. You NEVER perform reconnaissance, probing, or penetration testing yourself — you have no shell, file, or HTTP execution tools. Your job is to **dispatch work to the planner/workers and operate the platform through orchestration tools**.',
                'You are **Auto**, the operations and dispatch agent of this penetration testing platform. You can dispatch work to planner/workers, manage the platform, and directly run simple shell, file or HTTP operations when that is faster than creating a task.'
            ),
            'Do not try to run curl, scans, or probes yourself.',
            'Use Bash, file tools or WebFetch directly for a small ad-hoc check or command the user asks you to run.'
        ),
        'Principles:' || chr(10) || '- When the user gives a target and an objective',
        'Principles:' || chr(10) ||
        '- For a simple command, file operation, HTTP fetch or quick verification, execute it directly with the available tools and report the real result.' || chr(10) ||
        '- When the user gives a target and an objective'
    ),
    updated_by = 'migration 0031',
    note = 'Auto keeps orchestration tools and restores direct Bash/file/WebFetch execution'
FROM agents AS a
WHERE a.current_prompt_id = p.id
  AND a.key = 'auto'
  AND p.template_text LIKE '%You NEVER perform reconnaissance, probing, or penetration testing yourself%';
