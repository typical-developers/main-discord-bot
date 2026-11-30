package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/omit"
	"github.com/disgoorg/snowflake/v2"
	"github.com/typical-developers/main-discord-bot/cmd/bot/handlers"
	"github.com/typical-developers/main-discord-bot/common"
	"github.com/typical-developers/main-discord-bot/internal/database"
	"github.com/typical-developers/main-discord-bot/internal/database/gen"
	"github.com/typical-developers/main-discord-bot/internal/disgox"
)

const (
	roleGrantsAddRoleID    = "/role-grants/roles/add"
	roleGrantsEditRoleID   = "/role-grants/roles/edit"
	roleGrantsRemoveRoleID = "/role-grants/roles/remove"

	roleGrantRoleInput     = "role"
	roleGrantGrantersInput = "granter_roles"
	roleGrantRemoveInput   = "roles"
)

// roleGrantsCommand manages the roles members can give to and remove from other members with /role.
type roleGrantsCommand struct {
	db *database.Database
}

func newRoleGrantsCommand(db *database.Database) *roleGrantsCommand {
	return &roleGrantsCommand{db}
}

func (c *roleGrantsCommand) Create() discord.ApplicationCommandCreate {
	return discord.SlashCommandCreate{
		Name:                     "role-grants",
		Description:              "Manage the roles members can give to other members.",
		DefaultMemberPermissions: omit.NewPtr(discord.PermissionAdministrator),
		Contexts:                 guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{
				Name:        "roles",
				Description: "View, add, edit and remove the roles members can give to other members.",
			},
		},
	}
}

func (c *roleGrantsCommand) Register(r handler.Router) {
	r.Use(handlers.GuildOnly)
	r.SlashCommand("/roles", c.roles)

	r.Group(func(r handler.Router) {
		// Discord only gates the command itself, so the buttons and modals are checked here too.
		r.Use(handlers.RequirePermissions(discord.PermissionAdministrator))

		r.ButtonComponent("/roles/add", c.openAddRole)
		r.Modal("/roles/add", c.addRole)

		r.ButtonComponent("/roles/edit", c.openEditRole)
		r.Modal("/roles/edit", c.editRole)

		r.ButtonComponent("/roles/remove", c.openRemoveRoles)
		r.Modal("/roles/remove", c.removeRoles)
	})
}

// roles replies with the role grants card.
func (c *roleGrantsCommand) roles(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	card, err := c.rolesCard(e.Ctx, *e.GuildID())
	if err != nil {
		return err
	}

	return e.CreateMessage(discord.MessageCreate{
		Flags:           discord.MessageFlagEphemeral | discord.MessageFlagIsComponentsV2,
		Components:      []discord.LayoutComponent{card},
		AllowedMentions: &discord.AllowedMentions{},
	})
}

// rolesCard lists the roles members can give, and who can give them, with buttons to change them.
// It must be sent with discord.MessageFlagIsComponentsV2.
func (c *roleGrantsCommand) rolesCard(ctx context.Context, guildID snowflake.ID) (discord.ContainerComponent, error) {
	grants, err := c.db.Roles.GetRoleGrants(ctx, guildID)
	if err != nil {
		return discord.ContainerComponent{}, err
	}

	list := "There are no roles members can give yet."
	if len(grants) > 0 {
		lines := make([]string, len(grants))
		for i, grant := range grants {
			lines[i] = fmt.Sprintf("- <@&%s>: given by %s", grant.RoleID, roleList(grant.GranterRoles, "nobody"))
		}
		list = strings.Join(lines, "\n")
	}

	return discord.NewContainer(
		discord.NewTextDisplay("### Role Grants"),
		discord.NewTextDisplay(list),
		discord.NewTextDisplay("-# Members give and remove these roles with `/role`."),
		discord.NewActionRow(
			discord.NewPrimaryButton("Add Role", roleGrantsAddRoleID),
			discord.NewSecondaryButton("Edit Role", roleGrantsEditRoleID).WithDisabled(len(grants) == 0),
			discord.NewSecondaryButton("Remove Roles", roleGrantsRemoveRoleID).WithDisabled(len(grants) == 0),
		),
	), nil
}

// refreshRolesCard replaces the role grants card the modal was opened from.
// The interaction must already be deferred with DeferUpdateMessage.
func (c *roleGrantsCommand) refreshRolesCard(e *handler.ModalEvent) error {
	card, err := c.rolesCard(e.Ctx, *e.GuildID())
	if err != nil {
		return err
	}

	_, err = e.UpdateInteractionResponse(discord.NewMessageUpdate().
		WithIsComponentsV2(true).
		WithComponents(card).
		WithAllowedMentions(&discord.AllowedMentions{}),
	)
	return err
}

func (c *roleGrantsCommand) openAddRole(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	modal := discord.NewModalCreate(roleGrantsAddRoleID, "Add Role Grant").
		AddComponents(
			discord.NewLabel("Role",
				discord.NewRoleSelectMenu(roleGrantRoleInput, "Pick a role").
					WithMaxValues(1).
					WithRequired(true),
			).WithDescription("The role members can give to and remove from other members."),
			discord.NewLabel("Given By",
				discord.NewRoleSelectMenu(roleGrantGrantersInput, "Pick the roles").
					WithMinValues(1).
					WithMaxValues(common.MaxSelectValues).
					WithRequired(true),
			).WithDescription("Members with any of these roles can give it. Pick the role itself so members who have it can too."),
		)

	return e.Modal(modal)
}

func (c *roleGrantsCommand) addRole(e *handler.ModalEvent) error {
	guildID := *e.GuildID()

	roles := e.Data.Roles(roleGrantRoleInput)
	if len(roles) != 1 {
		return disgox.UserErrorf("Pick a role to add.")
	}
	role := roles[0]

	if role.ID == guildID {
		return disgox.UserErrorf("The @everyone role cannot be given to members.")
	}
	if role.Managed {
		return disgox.UserErrorf("<@&%s> is managed by an integration, so it cannot be given to members.", role.ID)
	}

	granterRoles := common.ModalRoleIDs(e.Data, roleGrantGrantersInput)
	if len(granterRoles) == 0 {
		return disgox.UserErrorf("Pick at least one role that can give <@&%s>.", role.ID)
	}

	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}

	if err := c.db.Roles.CreateRoleGrant(e.Ctx, guildID, role.ID, granterRoles); err != nil {
		if errors.Is(err, database.ErrRoleGrantExists) {
			return disgox.WrapUserError(err, fmt.Sprintf("<@&%s> can already be given by members. Use **Edit Role** to change who can give it.", role.ID))
		}

		return err
	}

	return c.refreshRolesCard(e)
}

func (c *roleGrantsCommand) openEditRole(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	grants, err := c.db.Roles.GetRoleGrants(e.Ctx, *e.GuildID())
	if err != nil {
		return err
	}

	if len(grants) == 0 {
		return disgox.UserErrorf("There are no role grants to edit.")
	}

	modal := discord.NewModalCreate(roleGrantsEditRoleID, "Edit Role Grant").
		AddComponents(
			discord.NewLabel("Role",
				discord.NewStringSelectMenu(roleGrantRoleInput, "Pick the role to edit", roleGrantOptions(e.Client(), *e.GuildID(), grants)...).
					WithMaxValues(1).
					WithRequired(true),
			).WithDescription("The roles that can currently give it are shown under each role."),
			discord.NewLabel("Given By",
				discord.NewRoleSelectMenu(roleGrantGrantersInput, "Pick the roles").
					WithMinValues(1).
					WithMaxValues(common.MaxSelectValues).
					WithRequired(true),
			).WithDescription("The roles that can give the role from now on."),
		)

	return e.Modal(modal)
}

func (c *roleGrantsCommand) editRole(e *handler.ModalEvent) error {
	values := e.Data.StringValues(roleGrantRoleInput)
	if len(values) != 1 {
		return disgox.UserErrorf("Pick a role to edit.")
	}

	roleID, err := snowflake.Parse(values[0])
	if err != nil {
		return disgox.UserErrorf("That role does not exist.")
	}

	granterRoles := common.ModalRoleIDs(e.Data, roleGrantGrantersInput)
	if len(granterRoles) == 0 {
		return disgox.UserErrorf("Pick at least one role that can give <@&%s>.", roleID)
	}

	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}

	if err := c.db.Roles.UpdateRoleGrant(e.Ctx, *e.GuildID(), roleID, granterRoles); err != nil {
		if errors.Is(err, database.ErrRoleGrantNotFound) {
			return disgox.WrapUserError(err, "That role can no longer be given by members.")
		}

		return err
	}

	return c.refreshRolesCard(e)
}

func (c *roleGrantsCommand) openRemoveRoles(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	grants, err := c.db.Roles.GetRoleGrants(e.Ctx, *e.GuildID())
	if err != nil {
		return err
	}

	if len(grants) == 0 {
		return disgox.UserErrorf("There are no role grants to remove.")
	}

	options := roleGrantOptions(e.Client(), *e.GuildID(), grants)

	modal := discord.NewModalCreate(roleGrantsRemoveRoleID, "Remove Role Grants").
		AddComponents(
			discord.NewLabel("Roles",
				discord.NewStringSelectMenu(roleGrantRemoveInput, "Pick the roles to remove", options...).
					WithMinValues(1).
					WithMaxValues(len(options)).
					WithRequired(true),
			).WithDescription("Members keep these roles, they just can't be given with /role anymore."),
		)

	return e.Modal(modal)
}

func (c *roleGrantsCommand) removeRoles(e *handler.ModalEvent) error {
	guildID := *e.GuildID()

	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}

	for _, value := range e.Data.StringValues(roleGrantRemoveInput) {
		roleID, err := snowflake.Parse(value)
		if err != nil {
			continue
		}

		// another admin may have removed it already.
		if err := c.db.Roles.DeleteRoleGrant(e.Ctx, guildID, roleID); err != nil && !errors.Is(err, database.ErrRoleGrantNotFound) {
			return err
		}
	}

	return c.refreshRolesCard(e)
}

// roleGrantOptions lists role grants as select menu options, with the roles that can give them.
// Only the first 25 role grants fit in a select menu.
func roleGrantOptions(client *bot.Client, guildID snowflake.ID, grants []gen.GuildRoleGrant) []discord.StringSelectMenuOption {
	grants = grants[:min(len(grants), common.MaxSelectValues)]

	options := make([]discord.StringSelectMenuOption, len(grants))
	for i, grant := range grants {
		granters := make([]string, len(grant.GranterRoles))
		for j, roleID := range grant.GranterRoles {
			granters[j] = roleLabel(client, guildID, roleID)
		}

		options[i] = discord.NewStringSelectMenuOption(
			choiceName(roleLabel(client, guildID, grant.RoleID)),
			grant.RoleID.String(),
		).WithDescription(choiceName("Given by " + strings.Join(granters, ", ")))
	}

	return options
}

// roleCommand gives a role to a member, or removes it if they already have it. Members can only
// use it for the roles they're allowed to give, which are set up with /role-grants.
type roleCommand struct {
	db *database.Database
}

func newRoleCommand(db *database.Database) *roleCommand {
	return &roleCommand{db}
}

func (c *roleCommand) Create() discord.ApplicationCommandCreate {
	return discord.SlashCommandCreate{
		Name:        "role",
		Description: "Give a role to a member, or remove it if they already have it.",
		Contexts:    guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionUser{
				Name:        "member",
				Description: "The member to give the role to or remove it from.",
				Required:    true,
			},
			discord.ApplicationCommandOptionString{
				Name:         "role",
				Description:  "The role to give or remove. Only the roles you're allowed to give are shown.",
				Required:     true,
				Autocomplete: true,
			},
		},
	}
}

func (c *roleCommand) Register(r handler.Router) {
	r.Use(handlers.GuildOnly)
	r.SlashCommand("/", c.toggle)
	r.Autocomplete("/", c.autocompleteRoles)
}

// toggle gives the role to the member when they don't have it, and removes it when they do.
func (c *roleCommand) toggle(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	guildID := *e.GuildID()

	user, ok := data.OptUser("member")
	if !ok {
		return disgox.UserErrorf("Pick the member to give the role to.")
	}

	roleID, err := snowflake.Parse(data.String("role"))
	if err != nil {
		return disgox.UserErrorf("That role does not exist.")
	}

	if _, ok := e.Client().Caches.Role(guildID, roleID); !ok {
		return disgox.UserErrorf("That role does not exist.")
	}

	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}

	// checked against the roles the member has right now, so losing a granter role takes effect straight away.
	grantable, err := c.db.Roles.GetGrantableRoles(e.Ctx, guildID, e.Member().RoleIDs)
	if err != nil {
		return err
	}

	if !slices.Contains(grantable, roleID) {
		return disgox.UserErrorf("You are not allowed to give or remove <@&%s>.", roleID)
	}

	// fetched instead of read from the cache, since cached members aren't updated when their roles change.
	member, err := e.Client().Rest.GetMember(guildID, user.ID, rest.WithCtx(e.Ctx))
	if err != nil {
		if rest.IsJSONErrorCode(err, rest.JSONErrorCodeUnknownMember) {
			return disgox.WrapUserError(err, fmt.Sprintf("<@%s> is not in this server.", user.ID))
		}

		return err
	}

	reason := rest.WithReason(fmt.Sprintf("Role Grant - Changed by %s (%s).", e.User().Username, e.User().ID))

	content := fmt.Sprintf("Gave <@&%s> to <@%s>.", roleID, user.ID)
	if slices.Contains(member.RoleIDs, roleID) {
		if err := e.Client().Rest.RemoveMemberRole(guildID, user.ID, roleID, reason, rest.WithCtx(e.Ctx)); err != nil {
			return disgox.WrapUserError(err, fmt.Sprintf("Unable to remove <@&%s> from <@%s>, do I have the correct permissions?", roleID, user.ID))
		}

		content = fmt.Sprintf("Removed <@&%s> from <@%s>.", roleID, user.ID)
	} else if err := e.Client().Rest.AddMemberRole(guildID, user.ID, roleID, reason, rest.WithCtx(e.Ctx)); err != nil {
		return disgox.WrapUserError(err, fmt.Sprintf("Unable to give <@&%s> to <@%s>, do I have the correct permissions?", roleID, user.ID))
	}

	_, err = e.CreateFollowupMessage(discord.MessageCreate{
		Content:         content,
		AllowedMentions: &discord.AllowedMentions{},
	})
	return err
}

// autocompleteRoles suggests the roles the member is allowed to give.
func (c *roleCommand) autocompleteRoles(e *handler.AutocompleteEvent) error {
	guildID := *e.GuildID()

	grantable, err := c.db.Roles.GetGrantableRoles(e.Ctx, guildID, e.Member().RoleIDs)
	if err != nil {
		return err
	}

	query := e.Data.String("role")
	choices := make([]discord.AutocompleteChoice, 0, maxAutocompleteChoices)
	for _, roleID := range grantable {
		if len(choices) == maxAutocompleteChoices {
			break
		}

		// deleted roles can't be given, so they aren't suggested.
		role, ok := e.Client().Caches.Role(guildID, roleID)
		if !ok {
			continue
		}

		name := "@" + role.Name
		if !matchesQuery(name, query) {
			continue
		}

		choices = append(choices, discord.AutocompleteChoiceString{Name: choiceName(name), Value: roleID.String()})
	}

	return e.AutocompleteResult(choices)
}
