package commands

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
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
	selfRolesAddID     = "/self-roles/add"
	selfRolesUpdateID  = "/self-roles/update/%d"
	claimRolesSelectID = "/claim-roles/select/%d"

	selfRolesNameInput          = "name"
	selfRolesRolesInput         = "roles"
	selfRolesRequiredRolesInput = "required_roles"
	selfRolesSingleRoleInput    = "single_role"

	// keeps category names short enough to show in autocomplete choices and card headings.
	maxSelfRoleCategoryName = 50
)

// selfRolesCommand manages the categories of roles members can claim for themselves with /claim-roles.
type selfRolesCommand struct {
	db *database.Database
}

func newSelfRolesCommand(db *database.Database) *selfRolesCommand {
	return &selfRolesCommand{db}
}

func (c *selfRolesCommand) Create() discord.ApplicationCommandCreate {
	categoryOption := discord.ApplicationCommandOptionString{
		Name:         "category",
		Description:  "The category of roles.",
		Required:     true,
		Autocomplete: true,
	}

	return discord.SlashCommandCreate{
		Name:                     "self-roles",
		Description:              "Manage the roles members can claim for themselves.",
		DefaultMemberPermissions: omit.NewPtr(discord.PermissionAdministrator),
		Contexts:                 guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{
				Name:        "add",
				Description: "Create a category of roles members can claim.",
			},
			discord.ApplicationCommandOptionSubCommand{
				Name:        "update",
				Description: "Update a category of roles members can claim.",
				Options:     []discord.ApplicationCommandOption{categoryOption},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name:        "remove",
				Description: "Remove a category of roles members can claim.",
				Options:     []discord.ApplicationCommandOption{categoryOption},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name:        "list",
				Description: "See the categories of roles members can claim.",
			},
		},
	}
}

func (c *selfRolesCommand) Register(r handler.Router) {
	r.Use(handlers.GuildOnly)

	r.SlashCommand("/add", c.add)
	r.SlashCommand("/update", c.update)
	r.SlashCommand("/remove", c.remove)
	r.SlashCommand("/list", c.list)

	r.Autocomplete("/update", c.autocompleteCategories)
	r.Autocomplete("/remove", c.autocompleteCategories)

	r.Group(func(r handler.Router) {
		// Discord only gates the command itself, so the modals are checked here too.
		r.Use(handlers.RequirePermissions(discord.PermissionAdministrator))
		r.Modal("/add", c.addSubmit)
		r.Modal("/update/{category}", c.updateSubmit)
	})
}

// selfRoleCategoryModal builds the category settings modal, filled in with the given category.
func selfRoleCategoryModal(customID, title string, category gen.GetSelfRoleCategoryRow) discord.ModalCreate {
	return discord.NewModalCreate(customID, title).
		AddComponents(
			discord.NewLabel("Name",
				discord.NewShortTextInput(selfRolesNameInput).
					WithValue(category.Name).
					WithPlaceholder("e.g. Colors").
					WithMaxLength(maxSelfRoleCategoryName).
					WithRequired(true),
			).WithDescription("What members see when they claim roles from the category."),
			discord.NewLabel("Roles",
				discord.NewRoleSelectMenu(selfRolesRolesInput, "Pick the roles").
					WithMinValues(1).
					WithMaxValues(common.MaxSelectValues).
					WithRequired(true).
					SetDefaultValues(category.Roles...),
			).WithDescription("The roles members can claim. A role can only be in one category."),
			discord.NewLabel("Required Roles",
				discord.NewRoleSelectMenu(selfRolesRequiredRolesInput, "None").
					WithMinValues(0).
					WithMaxValues(common.MaxSelectValues).
					WithRequired(false).
					SetDefaultValues(category.RequiredRoles...),
			).WithDescription("Members need any of these roles to claim from the category. None lets everyone claim."),
			discord.NewLabel("One Role Only", discord.CheckboxComponent{CustomID: selfRolesSingleRoleInput, Default: category.IsSingleRole}).
				WithDescription("Members can only have one role from the category at a time."),
		)
}

// selfRoleCategorySettings reads the category settings modal.
func selfRoleCategorySettings(e *handler.ModalEvent) (database.SelfRoleCategorySettings, error) {
	name := strings.TrimSpace(e.Data.Text(selfRolesNameInput))
	if name == "" {
		return database.SelfRoleCategorySettings{}, disgox.UserErrorf("The category needs a name.")
	}

	roles := e.Data.Roles(selfRolesRolesInput)
	if len(roles) == 0 {
		return database.SelfRoleCategorySettings{}, disgox.UserErrorf("Pick at least one role members can claim.")
	}

	roleIDs := make([]snowflake.ID, len(roles))
	for i, role := range roles {
		if role.ID == *e.GuildID() {
			return database.SelfRoleCategorySettings{}, disgox.UserErrorf("The @everyone role cannot be claimed.")
		}
		if role.Managed {
			return database.SelfRoleCategorySettings{}, disgox.UserErrorf("<@&%s> is managed by an integration, so it cannot be given to members.", role.ID)
		}

		roleIDs[i] = role.ID
	}

	return database.SelfRoleCategorySettings{
		Name:          name,
		IsSingleRole:  common.ModalCheckbox(e.Data, selfRolesSingleRoleInput),
		RequiredRoles: common.ModalRoleIDs(e.Data, selfRolesRequiredRolesInput),
		Roles:         roleIDs,
	}, nil
}

// add opens the settings modal for a new category. The category is created when the modal is submitted.
func (c *selfRolesCommand) add(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return e.Modal(selfRoleCategoryModal(selfRolesAddID, "New Self Role Category", gen.GetSelfRoleCategoryRow{}))
}

func (c *selfRolesCommand) addSubmit(e *handler.ModalEvent) error {
	settings, err := selfRoleCategorySettings(e)
	if err != nil {
		return err
	}

	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}

	if err := c.db.Roles.CreateSelfRoleCategory(e.Ctx, *e.GuildID(), settings); err != nil {
		switch {
		case errors.Is(err, database.ErrSelfRoleCategoryExists):
			return disgox.WrapUserError(err, fmt.Sprintf("There is already a category called **%s**.", settings.Name))
		case errors.Is(err, database.ErrSelfRoleInOtherCategory):
			return disgox.WrapUserError(err, "One of those roles is already in another category. A role can only be in one category.")
		}

		return err
	}

	_, err = e.CreateFollowupMessage(discord.MessageCreate{
		Content: fmt.Sprintf("Members can now claim roles from **%s** with `/claim-roles`.", settings.Name),
	})
	return err
}

// update opens the settings modal, filled in with the category's current settings.
func (c *selfRolesCommand) update(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	categoryID, err := strconv.ParseInt(data.String("category"), 10, 64)
	if err != nil {
		return disgox.UserErrorf("That category does not exist.")
	}

	category, err := c.db.Roles.GetSelfRoleCategory(e.Ctx, *e.GuildID(), categoryID)
	if err != nil {
		if errors.Is(err, database.ErrSelfRoleCategoryNotFound) {
			return disgox.WrapUserError(err, "That category does not exist.")
		}

		return err
	}

	return e.Modal(selfRoleCategoryModal(fmt.Sprintf(selfRolesUpdateID, categoryID), "Update Self Role Category", category))
}

func (c *selfRolesCommand) updateSubmit(e *handler.ModalEvent) error {
	categoryID, err := strconv.ParseInt(e.Vars["category"], 10, 64)
	if err != nil {
		return disgox.UserErrorf("That category does not exist.")
	}

	settings, err := selfRoleCategorySettings(e)
	if err != nil {
		return err
	}

	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}

	if err := c.db.Roles.UpdateSelfRoleCategory(e.Ctx, *e.GuildID(), categoryID, settings); err != nil {
		switch {
		case errors.Is(err, database.ErrSelfRoleCategoryNotFound):
			return disgox.WrapUserError(err, "That category no longer exists.")
		case errors.Is(err, database.ErrSelfRoleCategoryExists):
			return disgox.WrapUserError(err, fmt.Sprintf("There is already a category called **%s**.", settings.Name))
		case errors.Is(err, database.ErrSelfRoleInOtherCategory):
			return disgox.WrapUserError(err, "One of those roles is already in another category. A role can only be in one category.")
		}

		return err
	}

	_, err = e.CreateFollowupMessage(discord.MessageCreate{Content: fmt.Sprintf("The category **%s** has been updated.", settings.Name)})
	return err
}

func (c *selfRolesCommand) remove(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	categoryID, err := strconv.ParseInt(data.String("category"), 10, 64)
	if err != nil {
		return disgox.UserErrorf("That category does not exist.")
	}

	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}

	if err := c.db.Roles.DeleteSelfRoleCategory(e.Ctx, *e.GuildID(), categoryID); err != nil {
		if errors.Is(err, database.ErrSelfRoleCategoryNotFound) {
			return disgox.WrapUserError(err, "That category does not exist.")
		}

		return err
	}

	_, err = e.CreateFollowupMessage(discord.MessageCreate{Content: "The category has been removed. Members keep the roles they claimed from it."})
	return err
}

func (c *selfRolesCommand) list(_ discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	if err := e.DeferCreateMessage(true); err != nil {
		return err
	}

	categories, err := c.db.Roles.GetSelfRoleCategories(e.Ctx, *e.GuildID())
	if err != nil {
		return err
	}

	if len(categories) == 0 {
		_, err = e.CreateFollowupMessage(discord.MessageCreate{Content: "There are no self role categories yet. Create one with `/self-roles add`."})
		return err
	}

	lines := make([]string, len(categories))
	for i, category := range categories {
		limit := "any of"
		if category.IsSingleRole {
			limit = "one of"
		}

		lines[i] = fmt.Sprintf("- **%s**: %s %s\n  -# Requires: %s",
			category.Name, limit, roleList(category.Roles, "no roles"), roleList(category.RequiredRoles, "nothing"),
		)
	}

	_, err = e.CreateFollowupMessage(discord.MessageCreate{
		Content:         "Members can claim these roles with `/claim-roles`:\n" + strings.Join(lines, "\n"),
		AllowedMentions: &discord.AllowedMentions{},
	})
	return err
}

// autocompleteCategories suggests the guild's self role categories.
func (c *selfRolesCommand) autocompleteCategories(e *handler.AutocompleteEvent) error {
	categories, err := c.db.Roles.GetSelfRoleCategories(e.Ctx, *e.GuildID())
	if err != nil {
		return err
	}

	query := e.Data.String("category")
	choices := make([]discord.AutocompleteChoice, 0, maxAutocompleteChoices)
	for _, category := range categories {
		if len(choices) == maxAutocompleteChoices {
			break
		}

		if !matchesQuery(category.Name, query) {
			continue
		}

		choices = append(choices, discord.AutocompleteChoiceString{Name: choiceName(category.Name), Value: strconv.FormatInt(category.CategoryID, 10)})
	}

	return e.AutocompleteResult(choices)
}

// claimRolesCommand lets members claim roles for themselves from the categories set up with /self-roles.
//
// It replies with a menu of the category's roles, with the ones the member has already picked.
// Picking a role claims it and unpicking a role removes it.
type claimRolesCommand struct {
	db *database.Database
}

func newClaimRolesCommand(db *database.Database) *claimRolesCommand {
	return &claimRolesCommand{db}
}

func (c *claimRolesCommand) Create() discord.ApplicationCommandCreate {
	return discord.SlashCommandCreate{
		Name:        "claim-roles",
		Description: "Claim roles for yourself.",
		Contexts:    guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionString{
				Name:         "category",
				Description:  "The category of roles to claim from.",
				Required:     true,
				Autocomplete: true,
			},
		},
	}
}

func (c *claimRolesCommand) Register(r handler.Router) {
	r.Use(handlers.GuildOnly)
	r.SlashCommand("/", c.open)
	r.Autocomplete("/", c.autocompleteCategories)
	// the menu is only sent in ephemeral messages, so only the member who opened it can use it.
	r.SelectMenuComponent("/select/{category}", c.claim)
}

// open replies with the menu for claiming roles from a category.
func (c *claimRolesCommand) open(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	categoryID, err := strconv.ParseInt(data.String("category"), 10, 64)
	if err != nil {
		return disgox.UserErrorf("That category does not exist.")
	}

	category, err := c.db.Roles.GetSelfRoleCategory(e.Ctx, *e.GuildID(), categoryID)
	if err != nil {
		if errors.Is(err, database.ErrSelfRoleCategoryNotFound) {
			return disgox.WrapUserError(err, "That category does not exist.")
		}

		return err
	}

	held := e.Member().RoleIDs
	if len(category.RequiredRoles) > 0 && !slices.ContainsFunc(held, func(roleID snowflake.ID) bool {
		return slices.Contains(category.RequiredRoles, roleID)
	}) {
		return disgox.UserErrorf("You need one of these roles to claim roles from **%s**: %s", category.Name, roleList(category.RequiredRoles, "None"))
	}

	card, err := c.claimCard(e.Client(), *e.GuildID(), category, held, "")
	if err != nil {
		return err
	}

	return e.CreateMessage(discord.MessageCreate{
		Flags:           discord.MessageFlagEphemeral | discord.MessageFlagIsComponentsV2,
		Components:      []discord.LayoutComponent{card},
		AllowedMentions: &discord.AllowedMentions{},
	})
}

// claim gives the member the roles they picked from the category and removes the ones they unpicked,
// then updates the menu.
func (c *claimRolesCommand) claim(data discord.SelectMenuInteractionData, e *handler.ComponentEvent) error {
	values, ok := data.(discord.StringSelectMenuInteractionData)
	if !ok {
		return nil
	}

	guildID := *e.GuildID()

	categoryID, err := strconv.ParseInt(e.Vars["category"], 10, 64)
	if err != nil {
		return fmt.Errorf("invalid self role category ID %q: %w", e.Vars["category"], err)
	}

	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}

	// the category may have changed since the menu was opened.
	category, err := c.db.Roles.GetSelfRoleCategory(e.Ctx, guildID, categoryID)
	if err != nil {
		if errors.Is(err, database.ErrSelfRoleCategoryNotFound) {
			return disgox.WrapUserError(err, "That category no longer exists.")
		}

		return err
	}

	held := e.Member().RoleIDs
	if len(category.RequiredRoles) > 0 && !slices.ContainsFunc(held, func(roleID snowflake.ID) bool {
		return slices.Contains(category.RequiredRoles, roleID)
	}) {
		return disgox.UserErrorf("You no longer have any of the roles needed to claim roles from **%s**.", category.Name)
	}

	var picked []snowflake.ID
	for _, value := range values.Values {
		roleID, err := snowflake.Parse(value)
		if err != nil || !slices.Contains(category.Roles, roleID) {
			continue
		}

		picked = append(picked, roleID)
	}

	if category.IsSingleRole && len(picked) > 1 {
		return disgox.UserErrorf("You can only have one role from **%s**.", category.Name)
	}

	reason := rest.WithReason("Self Roles - Member claimed roles for themselves.")

	var added, removed []snowflake.ID
	failed := false
	for _, roleID := range category.Roles {
		has := slices.Contains(held, roleID)
		wants := slices.Contains(picked, roleID)

		switch {
		case wants && !has:
			if err := e.Client().Rest.AddMemberRole(guildID, e.User().ID, roleID, reason, rest.WithCtx(e.Ctx)); err != nil {
				slog.Error("failed to add self role", slog.String("role_id", roleID.String()), slog.Any("err", err))
				failed = true
				continue
			}

			added = append(added, roleID)
		case has && !wants:
			if err := e.Client().Rest.RemoveMemberRole(guildID, e.User().ID, roleID, reason, rest.WithCtx(e.Ctx)); err != nil {
				slog.Error("failed to remove self role", slog.String("role_id", roleID.String()), slog.Any("err", err))
				failed = true
				continue
			}

			removed = append(removed, roleID)
		}
	}

	held = slices.DeleteFunc(slices.Clone(held), func(roleID snowflake.ID) bool {
		return slices.Contains(removed, roleID)
	})
	held = append(held, added...)

	var status []string
	if len(added) > 0 {
		status = append(status, "**Claimed:** "+roleList(added, "None"))
	}
	if len(removed) > 0 {
		status = append(status, "**Removed:** "+roleList(removed, "None"))
	}
	if failed {
		status = append(status, "⚠️ Some roles could not be changed, please let a moderator know.")
	}
	if len(status) == 0 {
		status = append(status, "Nothing changed.")
	}

	card, err := c.claimCard(e.Client(), guildID, category, held, strings.Join(status, "\n"))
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

// claimCard builds the card for claiming roles from a category, with the roles in held already picked.
// status is shown under the menu when it isn't empty. It must be sent with discord.MessageFlagIsComponentsV2.
func (c *claimRolesCommand) claimCard(client *bot.Client, guildID snowflake.ID, category gen.GetSelfRoleCategoryRow, held []snowflake.ID, status string) (discord.ContainerComponent, error) {
	options := make([]discord.StringSelectMenuOption, 0, len(category.Roles))
	picked := 0
	for _, roleID := range category.Roles {
		// deleted roles can't be claimed.
		role, ok := client.Caches.Role(guildID, roleID)
		if !ok {
			continue
		}

		// a member may have been given more than one role from a single role category by hand,
		// and the menu can't show more picked roles than can be picked.
		isPicked := slices.Contains(held, roleID) && (!category.IsSingleRole || picked == 0)
		if isPicked {
			picked++
		}

		options = append(options, discord.StringSelectMenuOption{
			Label:   choiceName("@" + role.Name),
			Value:   roleID.String(),
			Default: isPicked,
		})
	}

	if len(options) == 0 {
		return discord.ContainerComponent{}, disgox.UserErrorf("There are no roles to claim from **%s**.", category.Name)
	}

	instructions := "Pick the roles you want. Roles you unpick are removed."
	maxValues := len(options)
	if category.IsSingleRole {
		instructions = "Pick the role you want. You can only have one role from this category."
		maxValues = 1
	}

	components := []discord.ContainerSubComponent{
		discord.NewTextDisplay("### " + category.Name),
		discord.NewTextDisplay(instructions),
		discord.NewActionRow(
			discord.NewStringSelectMenu(fmt.Sprintf(claimRolesSelectID, category.CategoryID), "Pick a role", options...).
				WithMinValues(0).
				WithMaxValues(maxValues),
		),
	}

	if status != "" {
		components = append(components, discord.NewTextDisplay(status))
	}

	return discord.NewContainer(components...), nil
}

// autocompleteCategories suggests the categories the member is allowed to claim roles from.
func (c *claimRolesCommand) autocompleteCategories(e *handler.AutocompleteEvent) error {
	categories, err := c.db.Roles.GetSelfRoleCategories(e.Ctx, *e.GuildID())
	if err != nil {
		return err
	}

	held := e.Member().RoleIDs
	query := e.Data.String("category")
	choices := make([]discord.AutocompleteChoice, 0, maxAutocompleteChoices)
	for _, category := range categories {
		if len(choices) == maxAutocompleteChoices {
			break
		}

		if len(category.RequiredRoles) > 0 && !slices.ContainsFunc(held, func(roleID snowflake.ID) bool {
			return slices.Contains(category.RequiredRoles, roleID)
		}) {
			continue
		}

		if !matchesQuery(category.Name, query) {
			continue
		}

		choices = append(choices, discord.AutocompleteChoiceString{Name: choiceName(category.Name), Value: strconv.FormatInt(category.CategoryID, 10)})
	}

	return e.AutocompleteResult(choices)
}
