-- name: GetRoleGrants :many
SELECT * FROM guild_role_grants
WHERE
    guild_id = @guild_id
ORDER BY created_at, role_id;

-- name: GetGrantableRoles :many
-- Returns the roles a member with the given roles can grant.
SELECT role_id
FROM guild_role_grants
WHERE
    guild_id = @guild_id
    AND granter_roles && @member_roles::SNOWFLAKE[]
ORDER BY created_at, role_id;

-- name: InsertRoleGrant :exec
INSERT INTO guild_role_grants (guild_id, role_id, granter_roles)
VALUES (@guild_id, @role_id, @granter_roles::SNOWFLAKE[]);

-- name: UpdateRoleGrant :execrows
UPDATE guild_role_grants SET
    granter_roles = @granter_roles::SNOWFLAKE[]
WHERE
    guild_id = @guild_id
    AND role_id = @role_id;

-- name: DeleteRoleGrant :execrows
DELETE FROM guild_role_grants
WHERE
    guild_id = @guild_id
    AND role_id = @role_id;

-- name: GetSelfRoleCategories :many
SELECT
    guild_self_role_categories.category_id,
    guild_self_role_categories.name,
    guild_self_role_categories.is_single_role,
    guild_self_role_categories.required_roles,

    COALESCE(
        ARRAY_AGG(guild_self_roles.role_id ORDER BY guild_self_roles.role_id)
            FILTER (WHERE guild_self_roles.role_id IS NOT NULL),
        '{}'
    )::SNOWFLAKE[] AS roles
FROM guild_self_role_categories
LEFT JOIN guild_self_roles
    ON guild_self_roles.category_id = guild_self_role_categories.category_id
WHERE
    guild_self_role_categories.guild_id = @guild_id
GROUP BY guild_self_role_categories.category_id
ORDER BY lower(guild_self_role_categories.name), guild_self_role_categories.category_id;

-- name: GetSelfRoleCategory :one
SELECT
    guild_self_role_categories.category_id,
    guild_self_role_categories.name,
    guild_self_role_categories.is_single_role,
    guild_self_role_categories.required_roles,

    COALESCE(
        ARRAY_AGG(guild_self_roles.role_id ORDER BY guild_self_roles.role_id)
            FILTER (WHERE guild_self_roles.role_id IS NOT NULL),
        '{}'
    )::SNOWFLAKE[] AS roles
FROM guild_self_role_categories
LEFT JOIN guild_self_roles
    ON guild_self_roles.category_id = guild_self_role_categories.category_id
WHERE
    guild_self_role_categories.guild_id = @guild_id
    AND guild_self_role_categories.category_id = @category_id
GROUP BY guild_self_role_categories.category_id;

-- name: InsertSelfRoleCategory :one
INSERT INTO guild_self_role_categories (guild_id, name, is_single_role, required_roles)
VALUES (@guild_id, @name, @is_single_role, @required_roles::SNOWFLAKE[])
RETURNING category_id;

-- name: UpdateSelfRoleCategory :execrows
UPDATE guild_self_role_categories SET
    name = @name,
    is_single_role = @is_single_role,
    required_roles = @required_roles::SNOWFLAKE[]
WHERE
    guild_id = @guild_id
    AND category_id = @category_id;

-- name: DeleteSelfRoleCategory :execrows
DELETE FROM guild_self_role_categories
WHERE
    guild_id = @guild_id
    AND category_id = @category_id;

-- name: ClearSelfRoles :exec
-- Removes every role from a category, so they can be replaced with InsertSelfRoles.
DELETE FROM guild_self_roles
WHERE
    guild_id = @guild_id
    AND category_id = @category_id;

-- name: InsertSelfRoles :exec
INSERT INTO guild_self_roles (guild_id, category_id, role_id)
SELECT @guild_id::SNOWFLAKE, @category_id::BIGINT, UNNEST(@role_ids::SNOWFLAKE[]);
