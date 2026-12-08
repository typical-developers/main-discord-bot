package commands

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"sync"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/snowflake/v2"
	"github.com/typical-developers/main-discord-bot/cmd/bot/handlers"
	"github.com/typical-developers/main-discord-bot/internal/database"
	"github.com/typical-developers/main-discord-bot/internal/disgox"
	"github.com/typical-developers/main-discord-bot/internal/emojis"
	"github.com/typical-developers/main-discord-bot/internal/ptr"
	"github.com/typical-developers/main-discord-bot/internal/render"
)

// profileCards is shared by /server-profile and the "Get User's Profile" context menu.
type profileCards struct {
	db *database.Database
	// draws the graph view.
	charts *activityChartCommand
	// avatars and role icons; each card has at most two.
	images *render.ImageCache
}

func newProfileCards(db *database.Database, charts *activityChartCommand) *profileCards {
	return &profileCards{db: db, charts: charts, images: render.NewImageCache(100)}
}

// profileImageOpts asks Discord for avatars as PNGs big enough for the profile card at 2x.
var profileImageOpts = []discord.CDNOpt{discord.WithSize(256), discord.WithFormat(discord.FileFormatPNG)}

// send replies to a command with a member's profile card.
func (p *profileCards) send(e *handler.CommandEvent, memberID snowflake.ID) error {
	member, err := disgox.GetMember(e.Client(), *e.GuildID(), memberID)
	if err != nil {
		return disgox.WrapUserError(err, "Unable to fetch the member's details.")
	}

	if err := e.DeferCreateMessage(false); err != nil {
		return err
	}

	update, err := p.renderCard(e.Ctx, e.Client(), *e.GuildID(), member)
	if err != nil {
		return err
	}

	_, err = e.UpdateInteractionResponse(update)
	return err
}

// profileView is what a profile message shows: the member's profile card or their activity graph.
type profileView string

const (
	profileViewCard  profileView = "card"
	profileViewGraph profileView = "graph"
)

// show handles the buttons under a profile, "/card/{member}" and "/graph/{member}". The toggle
// switches to the other view and the refresh button redraws the view already shown, for whichever
// member the profile is of. Only the member who ran the command can press them (see
// RequireOriginalInvoker).
func (p *profileCards) show(view profileView) func(discord.ButtonInteractionData, *handler.ComponentEvent) error {
	return func(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
		// refresh buttons sent before the member was in the custom ID were only on the invoker's
		// own card.
		memberID := e.User().ID
		if v, ok := e.Vars["member"]; ok {
			id, err := snowflake.Parse(v)
			if err != nil {
				return fmt.Errorf("invalid profile member %q: %w", v, err)
			}
			memberID = id
		}

		if err := e.DeferUpdateMessage(); err != nil {
			return err
		}

		var update discord.MessageUpdate
		switch view {
		case profileViewGraph:
			u, err := p.renderGraph(e.Ctx, e.Client(), *e.GuildID(), memberID)
			if err != nil {
				return err
			}
			update = u
		default:
			member, err := disgox.GetMember(e.Client(), *e.GuildID(), memberID)
			if err != nil {
				return disgox.WrapUserError(err, "Unable to fetch the member's details.")
			}
			u, err := p.renderCard(e.Ctx, e.Client(), *e.GuildID(), member)
			if err != nil {
				return err
			}
			update = u
		}

		_, err := e.UpdateInteractionResponse(update)
		return err
	}
}

// renderCard builds a member's profile card message.
func (p *profileCards) renderCard(ctx context.Context, client *bot.Client, guildID snowflake.ID, member discord.Member) (discord.MessageUpdate, error) {
	card, err := p.load(ctx, client, guildID, member)
	if err != nil {
		return discord.MessageUpdate{}, err
	}

	file, err := p.draw(ctx, card)
	if err != nil {
		return discord.MessageUpdate{}, err
	}

	return profileMessage(file, profileViewCard, member.User.ID), nil
}

// renderGraph builds a member's activity graph message, the same graph as
// /activity-chart member over its default range.
func (p *profileCards) renderGraph(ctx context.Context, client *bot.Client, guildID snowflake.ID, memberID snowflake.ID) (discord.MessageUpdate, error) {
	file, err := p.charts.draw(ctx, client, guildID, &memberID, activityChartDefaultDays)
	if err != nil {
		return discord.MessageUpdate{}, err
	}

	return profileMessage(file, profileViewGraph, memberID), nil
}

// profileMessage is a profile message showing a view, with a button to switch to the other view
// followed by one to refresh it.
func profileMessage(file *discord.File, view profileView, memberID snowflake.ID) discord.MessageUpdate {
	other, otherEmoji := profileViewGraph, emojis.EmojiGraph
	if view == profileViewGraph {
		other, otherEmoji = profileViewCard, emojis.EmojiCard
	}

	components := []discord.LayoutComponent{
		discord.NewActionRow(
			discord.NewSecondaryButton("", fmt.Sprintf("/server-profile/%s/%s", other, memberID)).
				WithEmoji(emojis.Component(otherEmoji)),
			discord.NewSecondaryButton("", fmt.Sprintf("/server-profile/%s/%s", view, memberID)).
				WithEmoji(emojis.Component(emojis.EmojiRefresh)),
		),
	}

	return discord.MessageUpdate{
		Files: []*discord.File{file},
		// drops the previous image when the message is updated.
		Attachments: &[]discord.AttachmentUpdate{},
		Embeds:      &[]discord.Embed{},
		Components:  &components,
	}
}

type serverProfileCommand struct {
	cards *profileCards
}

func newServerProfileCommand(cards *profileCards) *serverProfileCommand {
	return &serverProfileCommand{cards}
}

func (c *serverProfileCommand) Create() discord.ApplicationCommandCreate {
	return discord.SlashCommandCreate{
		Name:        "server-profile",
		Description: "Get information on a server member!",
		Contexts:    guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionUser{
				Name:        "user",
				Description: "The member you'd like to see the profile of. Defaults to you.",
			},
		},
	}
}

func (c *serverProfileCommand) Register(r handler.Router) {
	r.Use(handlers.GuildOnly)
	r.SlashCommand("/", c.profile)
	r.Group(func(r handler.Router) {
		r.Use(handlers.RequireOriginalInvoker)
		r.ButtonComponent("/card/{member}", c.cards.show(profileViewCard))
		r.ButtonComponent("/graph/{member}", c.cards.show(profileViewGraph))
		// the refresh button on cards sent before the graph view was added.
		r.ButtonComponent("/refresh", c.cards.show(profileViewCard))
	})
}

func (c *serverProfileCommand) profile(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	memberID := e.User().ID
	if user, ok := data.OptUser("user"); ok {
		memberID = user.ID
	}

	return c.cards.send(e, memberID)
}

type userProfileMenuCommand struct {
	cards *profileCards
}

func newUserProfileMenuCommand(cards *profileCards) *userProfileMenuCommand {
	return &userProfileMenuCommand{cards}
}

func (c *userProfileMenuCommand) Create() discord.ApplicationCommandCreate {
	return discord.UserCommandCreate{
		Name:     "Get User's Profile",
		Contexts: guildOnly,
	}
}

func (c *userProfileMenuCommand) Register(r handler.Router) {
	r.Use(handlers.GuildOnly)
	r.UserCommand("/", c.profile)
}

func (c *userProfileMenuCommand) profile(data discord.UserCommandInteractionData, e *handler.CommandEvent) error {
	return c.cards.send(e, data.TargetUser().ID)
}

type profileCard struct {
	DisplayName string
	Username    string
	AvatarURL   string

	Points      int32
	AllTimeRank int64
	// 0 when the member has no points on that leaderboard.
	DailyRank   int32
	WeeklyRank  int32
	MonthlyRank int32
	YearlyRank  int32

	// nil when the member hasn't earned an activity role yet.
	CurrentRole *profileCardRole
	// nil when there's no higher activity role to earn.
	NextRole *profileCardProgress
}

type profileCardRole struct {
	Name string
	// the role's colour, or its gradient's colours. Empty when the role has no colour.
	Colors []int
	// empty when the role has no icon.
	IconURL        string
	RequiredPoints int32
}

// profileCardProgress is the progress from the current activity role to the next one.
type profileCardProgress struct {
	Current  int32
	Required int32
}

// load gathers everything shown on a member's chat activity profile card.
func (p *profileCards) load(ctx context.Context, client *bot.Client, guildID snowflake.ID, member discord.Member) (profileCard, error) {
	settings, err := p.db.Guilds.GetActivitySettings(ctx, guildID, database.ActivityTypeChat)
	if err != nil {
		return profileCard{}, err
	}

	if !settings.IsEnabled {
		return profileCard{}, disgox.UserErrorf("Chat activity tracking is not enabled for this server.")
	}

	profile, err := p.db.Members.GetProfile(ctx, guildID, member.User.ID)
	if err != nil {
		if errors.Is(err, database.ErrMemberProfileNotFound) {
			return profileCard{}, disgox.WrapUserError(err, fmt.Sprintf("<@%s> does not have a profile yet.", member.User.ID))
		}

		return profileCard{}, err
	}

	roleInfo, err := p.db.Members.GetActivityRoleInfo(ctx, guildID, database.ActivityTypeChat, profile.ChatActivity)
	if err != nil {
		return profileCard{}, err
	}

	rankings, err := p.db.Leaderboards.GetMemberRankings(ctx, guildID, member.User.ID, database.ActivityTypeChat)
	if err != nil {
		return profileCard{}, err
	}

	// the points, all time rank and activity roles are added up across every linked server.
	// The daily, weekly and monthly ranks are only for this server.
	card := profileCard{
		DisplayName: member.EffectiveName(),
		Username:    member.User.Username,
		AvatarURL:   member.EffectiveAvatarURL(profileImageOpts...),
		Points:      profile.ChatActivity,
		AllTimeRank: profile.ChatActivityRank,
		DailyRank:   rankings.DailyLeaderboardRank,
		WeeklyRank:  rankings.WeeklyLeaderboardRank,
		MonthlyRank: rankings.MonthlyLeaderboardRank,
		YearlyRank:  rankings.YearlyLeaderboardRank,
	}

	if roleInfo.CurrentRoleID != nil {
		card.CurrentRole = &profileCardRole{
			Name:           disgox.RoleName(client, guildID, *roleInfo.CurrentRoleID),
			RequiredPoints: ptr.Value(roleInfo.CurrentRoleRequiredPoints),
		}

		if role, ok := client.Caches.Role(guildID, *roleInfo.CurrentRoleID); ok {
			card.CurrentRole.Colors = roleColors(role)
			if icon := role.IconURL(discord.WithSize(64), discord.WithFormat(discord.FileFormatPNG)); icon != nil {
				card.CurrentRole.IconURL = *icon
			}
		}
	}

	if roleInfo.NextRoleID != nil {
		// progress is counted from the current role, or from 0 when there isn't one.
		base := ptr.Value(roleInfo.CurrentRoleRequiredPoints)
		card.NextRole = &profileCardProgress{
			Current:  profile.ChatActivity - base,
			Required: ptr.Value(roleInfo.NextRoleRequiredPoints) - base,
		}
	}

	return card, nil
}

// roleColors returns a role's colour, or the colours of its gradient from left to right
// (holographic roles have three). It's empty when the role has no colour.
func roleColors(role discord.Role) []int {
	primary := role.RoleColors.PrimaryColor
	if primary == 0 {
		primary = role.Color
	}
	if primary == 0 {
		return nil
	}

	colors := []int{primary}
	for _, c := range []*int{role.RoleColors.SecondaryColor, role.RoleColors.TertiaryColor} {
		if c != nil {
			colors = append(colors, *c)
		}
	}
	return colors
}

// cardColors converts Discord colours (0xRRGGBB) for the renderer.
func cardColors(colors []int) []color.Color {
	out := make([]color.Color, len(colors))
	for i, c := range colors {
		out[i] = color.RGBA{uint8(c >> 16), uint8(c >> 8), uint8(c), 255}
	}
	return out
}

// draw draws a profile card as a PNG attachment.
func (p *profileCards) draw(ctx context.Context, card profileCard) (*discord.File, error) {
	fonts, err := render.DefaultFonts()
	if err != nil {
		return nil, err
	}

	// the images, and any emoji or fallback fonts the name and role need, are fetched together.
	var avatar, roleIcon image.Image
	var wg sync.WaitGroup
	wg.Go(func() { avatar = p.images.Fetch(ctx, card.AvatarURL) })
	texts := []string{card.DisplayName, card.Username}
	if card.CurrentRole != nil {
		wg.Go(func() { roleIcon = p.images.Fetch(ctx, card.CurrentRole.IconURL) })
		texts = append(texts, card.CurrentRole.Name)
	}
	wg.Go(func() { render.Prefetch(ctx, texts...) })
	wg.Wait()

	r := render.ProfileCard{
		Avatar:      avatar,
		DisplayName: card.DisplayName,
		Username:    card.Username,
		Chat: render.ActivityStats{
			Points:      int(card.Points),
			AllTimeRank: int(card.AllTimeRank),
			DailyRank:   int(card.DailyRank),
			WeeklyRank:  int(card.WeeklyRank),
			MonthlyRank: int(card.MonthlyRank),
			YearlyRank:  int(card.YearlyRank),
		},
	}

	if card.CurrentRole != nil {
		r.ChatRole = &render.ProfileRole{Name: card.CurrentRole.Name, Colors: cardColors(card.CurrentRole.Colors), Icon: roleIcon}
		// the chat panel is themed on the member's current activity role.
		r.ChatTheme = r.ChatRole.Colors
	}

	if card.NextRole != nil {
		r.Chat.Progress = &render.Progress{Current: int(card.NextRole.Current), Required: int(card.NextRole.Required)}
	}

	b, err := render.PNG(r, fonts, render.Scale)
	if err != nil {
		return nil, err
	}

	return discord.NewFile("profile-card.png", "", bytes.NewReader(b)), nil
}
