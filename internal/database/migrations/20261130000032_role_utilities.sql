-- +goose Up
-- Adds two ways for members to be given roles without needing to manage roles themselves.
--
-- Role grants let members give a role to, or remove it from, other members, as long as they have
-- one of the roles that are allowed to grant it.
--
-- Self roles let members claim roles for themselves. Self roles are put into categories, which can
-- require members to have certain roles and can limit members to one role from the category.

CREATE TABLE IF NOT EXISTS guild_role_grants (
    guild_id SNOWFLAKE NOT NULL REFERENCES guilds (guild_id) ON DELETE CASCADE,
    -- the role that can be granted.
    role_id SNOWFLAKE NOT NULL,
    -- members with any of these roles can grant the role.
    granter_roles SNOWFLAKE[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (guild_id, role_id)
);

--------------------------------------------------------------------------------

CREATE TABLE IF NOT EXISTS guild_self_role_categories (
    category_id BIGINT GENERATED ALWAYS AS IDENTITY,
    guild_id SNOWFLAKE NOT NULL REFERENCES guilds (guild_id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    -- members can only have one of the category's roles at a time.
    is_single_role BOOLEAN NOT NULL DEFAULT FALSE,
    -- members need any of these roles to claim from the category. empty lets every member claim.
    required_roles SNOWFLAKE[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (category_id),
    -- lets self roles reference the category and its guild together.
    UNIQUE (guild_id, category_id)
);

-- category names are unique per guild, ignoring case.
CREATE UNIQUE INDEX IF NOT EXISTS guild_self_role_categories_name_idx
    ON guild_self_role_categories (guild_id, lower(name));

CREATE TABLE IF NOT EXISTS guild_self_roles (
    guild_id SNOWFLAKE NOT NULL,
    category_id BIGINT NOT NULL,
    role_id SNOWFLAKE NOT NULL,
    FOREIGN KEY (guild_id, category_id)
        REFERENCES guild_self_role_categories (guild_id, category_id) ON DELETE CASCADE,
    -- a role can only be in one category.
    PRIMARY KEY (guild_id, role_id)
);

CREATE INDEX IF NOT EXISTS guild_self_roles_category_idx
    ON guild_self_roles (category_id);

-- +goose Down
DROP TABLE IF EXISTS guild_self_roles;
DROP TABLE IF EXISTS guild_self_role_categories;
DROP TABLE IF EXISTS guild_role_grants;
