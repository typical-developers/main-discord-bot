-- +goose Up
-- A log of profile migrations: whose profile was moved to whom, by who, and when. A migration
-- that covers linked guilds adds a row for each guild it moved a profile in.
--
-- There's no foreign key to guilds, so the history is kept even if a guild is removed.
CREATE TABLE IF NOT EXISTS guild_profile_migration_log (
    id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guild_id SNOWFLAKE NOT NULL,
    -- the member the profile was moved from.
    from_member_id SNOWFLAKE NOT NULL,
    -- the member the profile was moved to.
    to_member_id SNOWFLAKE NOT NULL,
    -- the user who ran the migration.
    migrated_by SNOWFLAKE NOT NULL,
    migrated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS guild_profile_migration_log_guild_idx
    ON guild_profile_migration_log (guild_id, migrated_at DESC);

-- +goose Down
DROP TABLE IF EXISTS guild_profile_migration_log;
