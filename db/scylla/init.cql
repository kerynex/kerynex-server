-- Create keyspace only. Table migrations are handled by golang-migrate.
CREATE KEYSPACE IF NOT EXISTS kerynex
    WITH replication = {'class': 'NetworkTopologyStrategy', 'replication_factor': 1}
    AND durable_writes = true;
