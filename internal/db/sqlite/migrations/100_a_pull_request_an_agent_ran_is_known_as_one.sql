-- "Have the digest skip comments on PRs an agent did not run"
--
-- Whether an agent ran a pull request, by owner/repo#number: its description
-- ends as Claude Code ends one, or a GitHub App opened it. Written as each of
-- its comments is kept; read when the room is told to an agent.
CREATE TABLE IF NOT EXISTS pulls_agents_ran (
    pull TEXT PRIMARY KEY,
    ran INTEGER NOT NULL
);
