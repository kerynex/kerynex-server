CREATE TABLE scoped_memories (
 owner_id int NOT NULL REFERENCES users(id),
 conversation_id bigint NOT NULL,
 agent_id int NOT NULL REFERENCES users(id),
 version bigserial NOT NULL UNIQUE,
 preference text NOT NULL CHECK (char_length(preference) BETWEEN 1 AND 512),
 PRIMARY KEY(owner_id,conversation_id,agent_id)
);
