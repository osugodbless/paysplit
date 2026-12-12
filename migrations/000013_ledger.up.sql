-- Double-entry ledger. Amounts are signed kobo: every journal's entries sum
-- to zero, and an account's balance is the sum of its entries.

CREATE SCHEMA ledger;

CREATE TABLE ledger.accounts (
    id             uuid PRIMARY KEY,
    -- NULL for system accounts, such as money arriving from or leaving to
    -- outside PaySplit.
    owner_id       uuid,
    kind           text NOT NULL CHECK (kind ~ '^[a-z][a-z_]{0,39}$'),
    name           text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    currency       text NOT NULL DEFAULT 'NGN' CHECK (currency ~ '^[A-Z]{3}$'),
    -- System accounts may go negative; user accounts never do.
    allow_negative boolean NOT NULL,
    -- Kept equal to the sum of the account's entries by Post.
    balance        bigint NOT NULL DEFAULT 0,
    created_at     timestamptz NOT NULL,

    CONSTRAINT accounts_no_negative CHECK (allow_negative OR balance >= 0),
    CONSTRAINT accounts_system_may_go_negative CHECK (owner_id IS NOT NULL OR allow_negative)
);

CREATE INDEX accounts_owner_idx ON ledger.accounts (owner_id, kind);
CREATE UNIQUE INDEX accounts_system_kind_key ON ledger.accounts (kind) WHERE owner_id IS NULL;

CREATE TABLE ledger.journals (
    id          uuid PRIMARY KEY,
    -- Unique per business event, so posting the same event twice is a no-op.
    reference   text NOT NULL CHECK (length(reference) BETWEEN 1 AND 200),
    kind        text NOT NULL CHECK (kind ~ '^[a-z][a-z_]{0,39}$'),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 500),
    metadata    jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(metadata) = 'object'),
    -- Set on a journal that reverses another; each is reversed at most once.
    reverses_id uuid REFERENCES ledger.journals (id),
    created_at  timestamptz NOT NULL,

    CONSTRAINT journals_reference_key UNIQUE (reference),
    CONSTRAINT journals_reverses_once UNIQUE (reverses_id)
);

CREATE TABLE ledger.entries (
    id          uuid PRIMARY KEY,
    journal_id  uuid NOT NULL REFERENCES ledger.journals (id),
    account_id  uuid NOT NULL REFERENCES ledger.accounts (id),
    amount      bigint NOT NULL CHECK (amount <> 0),
    -- The account's balance after this entry.
    balance     bigint NOT NULL,
    created_at  timestamptz NOT NULL,

    CONSTRAINT entries_one_per_account UNIQUE (journal_id, account_id)
);

CREATE INDEX entries_account_idx ON ledger.entries (account_id, created_at DESC, id DESC);

-- Checked at commit, once every entry of the journal is in.
CREATE FUNCTION ledger.check_journal_balanced() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    total bigint;
    n     integer;
BEGIN
    SELECT COALESCE(sum(amount), 0), count(*) INTO total, n
      FROM ledger.entries WHERE journal_id = NEW.journal_id;
    IF total <> 0 OR n < 2 THEN
        RAISE EXCEPTION 'ledger journal % is unbalanced: % entries summing to %', NEW.journal_id, n, total
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER entries_balanced
    AFTER INSERT ON ledger.entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION ledger.check_journal_balanced();

-- A journal with no entries is caught too.
CREATE FUNCTION ledger.check_journal_has_entries() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM ledger.entries WHERE journal_id = NEW.id) THEN
        RAISE EXCEPTION 'ledger journal % has no entries', NEW.id USING ERRCODE = 'check_violation';
    END IF;
    RETURN NULL;
END;
$$;

CREATE CONSTRAINT TRIGGER journals_have_entries
    AFTER INSERT ON ledger.journals
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION ledger.check_journal_has_entries();

CREATE FUNCTION ledger.reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION '% is append-only: % is not allowed', TG_TABLE_NAME, TG_OP
        USING ERRCODE = 'insufficient_privilege';
END;
$$;

CREATE TRIGGER journals_immutable BEFORE UPDATE OR DELETE ON ledger.journals
    FOR EACH ROW EXECUTE FUNCTION ledger.reject_change();
CREATE TRIGGER journals_no_truncate BEFORE TRUNCATE ON ledger.journals
    FOR EACH STATEMENT EXECUTE FUNCTION ledger.reject_change();
CREATE TRIGGER entries_immutable BEFORE UPDATE OR DELETE ON ledger.entries
    FOR EACH ROW EXECUTE FUNCTION ledger.reject_change();
CREATE TRIGGER entries_no_truncate BEFORE TRUNCATE ON ledger.entries
    FOR EACH STATEMENT EXECUTE FUNCTION ledger.reject_change();

-- Accounts are never deleted, and only their balance changes.
CREATE FUNCTION ledger.guard_account() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' OR NEW.id <> OLD.id OR NEW.owner_id IS DISTINCT FROM OLD.owner_id OR NEW.kind <> OLD.kind
       OR NEW.currency <> OLD.currency OR NEW.allow_negative <> OLD.allow_negative OR NEW.created_at <> OLD.created_at THEN
        RAISE EXCEPTION 'ledger account %: only name and balance may change', OLD.id
            USING ERRCODE = 'insufficient_privilege';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER accounts_guard BEFORE UPDATE OR DELETE ON ledger.accounts
    FOR EACH ROW EXECUTE FUNCTION ledger.guard_account();
CREATE TRIGGER accounts_no_truncate BEFORE TRUNCATE ON ledger.accounts
    FOR EACH STATEMENT EXECUTE FUNCTION ledger.reject_change();
