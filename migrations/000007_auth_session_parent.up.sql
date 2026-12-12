-- The session a refresh replaced, so a retry of the latest refresh can be
-- told apart from reuse of an older token.
ALTER TABLE auth.sessions ADD COLUMN parent_id uuid REFERENCES auth.sessions (id) ON DELETE CASCADE;

CREATE INDEX sessions_parent_idx ON auth.sessions (parent_id);
