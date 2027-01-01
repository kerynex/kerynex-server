CREATE TABLE agent_tasks (
 id bigint PRIMARY KEY, owner_id int NOT NULL REFERENCES users(id), agent_id int NOT NULL REFERENCES users(id),
 conversation_id bigint NOT NULL, active boolean NOT NULL DEFAULT true, snapshot bytea,
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tasks_owner ON agent_tasks(owner_id,id DESC);
CREATE INDEX tasks_agent ON agent_tasks(agent_id,id DESC);
CREATE INDEX tasks_retention ON agent_tasks(updated_at);
CREATE TABLE task_events (
 task_id bigint REFERENCES agent_tasks(id) ON DELETE CASCADE,
 run int NOT NULL, version bigint NOT NULL, snapshot bytea NOT NULL,
 PRIMARY KEY(task_id,version)
);
CREATE TABLE sandbox_posts (
 task_id bigint REFERENCES agent_tasks(id) ON DELETE CASCADE,
 run int NOT NULL, result_id text NOT NULL UNIQUE, target text NOT NULL, content text NOT NULL,
 PRIMARY KEY(task_id,run)
);
