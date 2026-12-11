-- Audit log (PRODUCT.md FR-26, FR-29, FR-33, 10.6, 11.1): an append-only
-- record of sensitive user, admin and system actions.
--
-- Rows are immutable: a trigger rejects UPDATE, DELETE and TRUNCATE.
-- Actors are not foreign keys: an actor may be a user, an admin, the system
-- or someone not signed in, and closing an account must keep its records
-- (PRODUCT.md 8.7).
-- IDs and times come from the application.

CREATE SCHEMA audit;

CREATE TABLE audit.audit_logs (
    id          uuid PRIMARY KEY,
    occurred_at timestamptz NOT NULL,
    actor_type  text NOT NULL CHECK (actor_type IN ('user', 'admin', 'system', 'anonymous')),
    actor_id    uuid,
    action      text NOT NULL CHECK (action ~ '^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$' AND length(action) <= 100),
    entity_type text CHECK (entity_type ~ '^[a-z][a-z0-9_]*$' AND length(entity_type) <= 50),
    entity_id   uuid,
    request_id  text CHECK (length(request_id) BETWEEN 1 AND 64),
    ip          inet,
    user_agent  text CHECK (length(user_agent) <= 512),
    metadata    jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(metadata) = 'object'),

    -- A user or admin always has an id; the system and anonymous never do.
    CONSTRAINT audit_logs_actor_id_matches_type CHECK ((actor_type IN ('system', 'anonymous')) = (actor_id IS NULL)),
    CONSTRAINT audit_logs_entity_pair CHECK ((entity_type IS NULL) = (entity_id IS NULL))
);

-- "What did this actor do", "what happened to this entity", newest first.
CREATE INDEX audit_logs_actor_idx ON audit.audit_logs (actor_type, actor_id, occurred_at DESC);
CREATE INDEX audit_logs_entity_idx ON audit.audit_logs (entity_type, entity_id, occurred_at DESC);
CREATE INDEX audit_logs_occurred_at_idx ON audit.audit_logs (occurred_at DESC);

CREATE FUNCTION audit.reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit.audit_logs is append-only: % is not allowed', TG_OP
        USING ERRCODE = 'restrict_violation';
END;
$$;

CREATE TRIGGER audit_logs_immutable
    BEFORE UPDATE OR DELETE ON audit.audit_logs
    FOR EACH ROW EXECUTE FUNCTION audit.reject_change();

CREATE TRIGGER audit_logs_no_truncate
    BEFORE TRUNCATE ON audit.audit_logs
    FOR EACH STATEMENT EXECUTE FUNCTION audit.reject_change();
