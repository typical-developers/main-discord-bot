package database

import (
	"context"
	"errors"

	"github.com/disgoorg/snowflake/v2"
	"github.com/jackc/pgx/v5"
	"github.com/typical-developers/main-discord-bot/internal/database/gen"
)

// Role grants let members give a role to, or remove it from, other members, as long as they have one
// of the roles that are allowed to grant it.
//
// Self roles let members claim roles for themselves. Self roles are put into categories, which can
// require members to have certain roles and can limit members to one role from the category.

type roles struct {
	db *Database
}

func newRoles(db *Database) *roles {
	return &roles{db}
}

// SelfRoleCategorySettings are all of a self role category's settings.
type SelfRoleCategorySettings struct {
	Name          string
	IsSingleRole  bool
	RequiredRoles []snowflake.ID
	Roles         []snowflake.ID
}

// GetRoleGrants returns every role that members can grant in a guild, in the order they were added.
func (r *roles) GetRoleGrants(ctx context.Context, guildID snowflake.ID) ([]gen.GuildRoleGrant, error) {
	return r.db.queries.GetRoleGrants(ctx, r.db.dbtx, guildID)
}

// GetGrantableRoles returns the roles a member with the given roles can grant.
func (r *roles) GetGrantableRoles(ctx context.Context, guildID snowflake.ID, memberRoles []snowflake.ID) ([]snowflake.ID, error) {
	return r.db.queries.GetGrantableRoles(ctx, r.db.dbtx, gen.GetGrantableRolesParams{
		GuildID:     guildID,
		MemberRoles: memberRoles,
	})
}

// CreateRoleGrant lets members with any of the granter roles grant a role.
func (r *roles) CreateRoleGrant(ctx context.Context, guildID, roleID snowflake.ID, granterRoles []snowflake.ID) error {
	if err := r.db.queries.InsertRoleGrant(ctx, r.db.dbtx, gen.InsertRoleGrantParams{
		GuildID:      guildID,
		RoleID:       roleID,
		GranterRoles: nonNilIDs(granterRoles),
	}); err != nil {
		switch pgErrorCode(err) {
		case pgUniqueViolation:
			return ErrRoleGrantExists
		case pgForeignKeyViolation:
			return ErrGuildNotFound
		}

		return err
	}

	return nil
}

// UpdateRoleGrant replaces the roles that can grant a role.
func (r *roles) UpdateRoleGrant(ctx context.Context, guildID, roleID snowflake.ID, granterRoles []snowflake.ID) error {
	affected, err := r.db.queries.UpdateRoleGrant(ctx, r.db.dbtx, gen.UpdateRoleGrantParams{
		GuildID:      guildID,
		RoleID:       roleID,
		GranterRoles: nonNilIDs(granterRoles),
	})
	if err != nil {
		return err
	}

	if affected == 0 {
		return ErrRoleGrantNotFound
	}

	return nil
}

// DeleteRoleGrant stops a role from being granted by members. Members keep the role.
func (r *roles) DeleteRoleGrant(ctx context.Context, guildID, roleID snowflake.ID) error {
	affected, err := r.db.queries.DeleteRoleGrant(ctx, r.db.dbtx, gen.DeleteRoleGrantParams{
		GuildID: guildID,
		RoleID:  roleID,
	})
	if err != nil {
		return err
	}

	if affected == 0 {
		return ErrRoleGrantNotFound
	}

	return nil
}

// GetSelfRoleCategories returns every self role category in a guild along with its roles, ordered by name.
func (r *roles) GetSelfRoleCategories(ctx context.Context, guildID snowflake.ID) ([]gen.GetSelfRoleCategoriesRow, error) {
	return r.db.queries.GetSelfRoleCategories(ctx, r.db.dbtx, guildID)
}

func (r *roles) GetSelfRoleCategory(ctx context.Context, guildID snowflake.ID, categoryID int64) (gen.GetSelfRoleCategoryRow, error) {
	category, err := r.db.queries.GetSelfRoleCategory(ctx, r.db.dbtx, gen.GetSelfRoleCategoryParams{
		GuildID:    guildID,
		CategoryID: categoryID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return gen.GetSelfRoleCategoryRow{}, ErrSelfRoleCategoryNotFound
		}

		return gen.GetSelfRoleCategoryRow{}, err
	}

	return category, nil
}

// CreateSelfRoleCategory creates a category of roles members can claim.
// A role can only be in one category, so nothing is created when one of the roles is already in another.
func (r *roles) CreateSelfRoleCategory(ctx context.Context, guildID snowflake.ID, settings SelfRoleCategorySettings) error {
	return r.db.WithTx(ctx, func(ctx context.Context, txDb *Database) error {
		categoryID, err := txDb.queries.InsertSelfRoleCategory(ctx, txDb.dbtx, gen.InsertSelfRoleCategoryParams{
			GuildID:       guildID,
			Name:          settings.Name,
			IsSingleRole:  settings.IsSingleRole,
			RequiredRoles: nonNilIDs(settings.RequiredRoles),
		})
		if err != nil {
			switch pgErrorCode(err) {
			case pgUniqueViolation:
				return ErrSelfRoleCategoryExists
			case pgForeignKeyViolation:
				return ErrGuildNotFound
			}

			return err
		}

		if err := txDb.queries.InsertSelfRoles(ctx, txDb.dbtx, gen.InsertSelfRolesParams{
			GuildID:    guildID,
			CategoryID: categoryID,
			RoleIds:    settings.Roles,
		}); err != nil {
			if pgErrorCode(err) == pgUniqueViolation {
				return ErrSelfRoleInOtherCategory
			}

			return err
		}

		return nil
	})
}

// UpdateSelfRoleCategory replaces all of a self role category's settings and roles.
func (r *roles) UpdateSelfRoleCategory(ctx context.Context, guildID snowflake.ID, categoryID int64, settings SelfRoleCategorySettings) error {
	return r.db.WithTx(ctx, func(ctx context.Context, txDb *Database) error {
		affected, err := txDb.queries.UpdateSelfRoleCategory(ctx, txDb.dbtx, gen.UpdateSelfRoleCategoryParams{
			GuildID:       guildID,
			CategoryID:    categoryID,
			Name:          settings.Name,
			IsSingleRole:  settings.IsSingleRole,
			RequiredRoles: nonNilIDs(settings.RequiredRoles),
		})
		if err != nil {
			if pgErrorCode(err) == pgUniqueViolation {
				return ErrSelfRoleCategoryExists
			}

			return err
		}

		if affected == 0 {
			return ErrSelfRoleCategoryNotFound
		}

		if err := txDb.queries.ClearSelfRoles(ctx, txDb.dbtx, gen.ClearSelfRolesParams{
			GuildID:    guildID,
			CategoryID: categoryID,
		}); err != nil {
			return err
		}

		if err := txDb.queries.InsertSelfRoles(ctx, txDb.dbtx, gen.InsertSelfRolesParams{
			GuildID:    guildID,
			CategoryID: categoryID,
			RoleIds:    settings.Roles,
		}); err != nil {
			if pgErrorCode(err) == pgUniqueViolation {
				return ErrSelfRoleInOtherCategory
			}

			return err
		}

		return nil
	})
}

// DeleteSelfRoleCategory deletes a self role category and its roles. Members keep the roles they claimed.
func (r *roles) DeleteSelfRoleCategory(ctx context.Context, guildID snowflake.ID, categoryID int64) error {
	affected, err := r.db.queries.DeleteSelfRoleCategory(ctx, r.db.dbtx, gen.DeleteSelfRoleCategoryParams{
		GuildID:    guildID,
		CategoryID: categoryID,
	})
	if err != nil {
		return err
	}

	if affected == 0 {
		return ErrSelfRoleCategoryNotFound
	}

	return nil
}
