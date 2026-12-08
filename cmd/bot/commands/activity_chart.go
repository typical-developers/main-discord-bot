package commands

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/handler"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/typical-developers/main-discord-bot/cmd/bot/handlers"
	"github.com/typical-developers/main-discord-bot/internal/database"
	"github.com/typical-developers/main-discord-bot/internal/disgox"
	"github.com/typical-developers/main-discord-bot/internal/emojis"
	"github.com/typical-developers/main-discord-bot/internal/render"
)

// activityChartCommand draws line graphs of the chat activity points granted per day, in the
// server or to one member, in the leaderboard card's style. Above the graph are the points granted
// today and over the last 7 and 30 days. Under it are the peak hours over the graph's range and,
// for a server, its top members over that range (hidden for now).
type activityChartCommand struct {
	db     *database.Database
	images *render.ImageCache
}

func newActivityChartCommand(db *database.Database) *activityChartCommand {
	return &activityChartCommand{
		db: db,
		// a server icon or avatar per chart, and the top members' avatars.
		images: render.NewImageCache(200),
	}
}

const (
	// activityChartDefaultDays is how many days a chart covers when no range is given.
	activityChartDefaultDays = 14
	// activityChartTopMembers is how many top members are listed under a server's chart. It's 0
	// for now, which hides the list; set it back to 3 to show it again.
	activityChartTopMembers = 0
)

var activityChartRanges = []discord.ApplicationCommandOptionChoiceInt{
	{Name: "Last 7 Days", Value: 7},
	{Name: "Last 14 Days", Value: 14},
	{Name: "Last 30 Days", Value: 30},
	{Name: "Last 90 Days", Value: 90},
}

func (c *activityChartCommand) Create() discord.ApplicationCommandCreate {
	rangeOption := discord.ApplicationCommandOptionInt{
		Name:        "range",
		Description: fmt.Sprintf("How many days to show, ending today (UTC). Defaults to the last %d days.", activityChartDefaultDays),
		Choices:     activityChartRanges,
	}

	return discord.SlashCommandCreate{
		Name:        "activity-chart",
		Description: "See the chat activity points granted per day!",
		Contexts:    guildOnly,
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionSubCommand{
				Name:        "server",
				Description: "See the chat activity points granted in the server per day.",
				Options:     []discord.ApplicationCommandOption{rangeOption},
			},
			discord.ApplicationCommandOptionSubCommand{
				Name:        "member",
				Description: "See the chat activity points a member was granted per day.",
				Options: []discord.ApplicationCommandOption{
					discord.ApplicationCommandOptionUser{
						Name:        "member",
						Description: "The member to see the chart of. Defaults to you.",
					},
					rangeOption,
				},
			},
		},
	}
}

func (c *activityChartCommand) Register(r handler.Router) {
	r.Use(handlers.GuildOnly)
	r.SlashCommand("/server", c.serverChart)
	r.SlashCommand("/member", c.memberChart)
	r.Group(func(r handler.Router) {
		r.Use(handlers.RequireOriginalInvoker)
		r.ButtonComponent("/refresh/{member}/{days}", c.refresh)
	})
}

func (c *activityChartCommand) serverChart(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	return c.reply(e, nil, chartDays(data))
}

func (c *activityChartCommand) memberChart(data discord.SlashCommandInteractionData, e *handler.CommandEvent) error {
	memberID := e.User().ID
	if user, ok := data.OptUser("member"); ok {
		memberID = user.ID
	}

	return c.reply(e, &memberID, chartDays(data))
}

// chartDays is the range picked for a chart, or the default.
func chartDays(data discord.SlashCommandInteractionData) int {
	if days, ok := data.OptInt("range"); ok {
		return days
	}
	return activityChartDefaultDays
}

func (c *activityChartCommand) reply(e *handler.CommandEvent, memberID *snowflake.ID, days int) error {
	if err := e.DeferCreateMessage(false); err != nil {
		return err
	}

	update, err := c.render(e.Ctx, e.Client(), *e.GuildID(), memberID, days)
	if err != nil {
		return err
	}

	_, err = e.UpdateInteractionResponse(update)
	return err
}

// refresh handles the refresh button under a chart. Only the member who ran the command can press
// it (see RequireOriginalInvoker).
func (c *activityChartCommand) refresh(_ discord.ButtonInteractionData, e *handler.ComponentEvent) error {
	member, err := snowflake.Parse(e.Vars["member"])
	if err != nil {
		return fmt.Errorf("invalid activity chart member %q: %w", e.Vars["member"], err)
	}
	days, err := strconv.Atoi(e.Vars["days"])
	if err != nil {
		return fmt.Errorf("invalid activity chart range %q: %w", e.Vars["days"], err)
	}

	// 0 is the server's chart.
	var memberID *snowflake.ID
	if member != 0 {
		memberID = &member
	}

	if err := e.DeferUpdateMessage(); err != nil {
		return err
	}

	update, err := c.render(e.Ctx, e.Client(), *e.GuildID(), memberID, days)
	if err != nil {
		return err
	}

	_, err = e.UpdateInteractionResponse(update)
	return err
}

// render builds a chart message: the server's when memberID is nil, otherwise the member's.
func (c *activityChartCommand) render(ctx context.Context, client *bot.Client, guildID snowflake.ID, memberID *snowflake.ID, days int) (discord.MessageUpdate, error) {
	days = clampChartDays(days)
	file, err := c.draw(ctx, client, guildID, memberID, days)
	if err != nil {
		return discord.MessageUpdate{}, err
	}

	refreshMember := snowflake.ID(0)
	if memberID != nil {
		refreshMember = *memberID
	}

	return discord.MessageUpdate{
		Files: []*discord.File{file},
		// drops the previous chart when the message is updated.
		Attachments: &[]discord.AttachmentUpdate{},
		Embeds:      &[]discord.Embed{},
		Components: &[]discord.LayoutComponent{
			discord.NewActionRow(
				discord.NewSecondaryButton("", fmt.Sprintf("/activity-chart/refresh/%s/%d", refreshMember, days)).
					WithEmoji(emojis.Component(emojis.EmojiRefresh)),
			),
		},
	}, nil
}

// clampChartDays keeps a chart's range between 1 day and the most days of points kept.
func clampChartDays(days int) int {
	return max(1, min(days, database.MaxDailyPointsDays))
}

// draw draws a chart as a PNG attachment: the server's when memberID is nil, otherwise the
// member's. It's also drawn for the graph view of /server-profile.
func (c *activityChartCommand) draw(ctx context.Context, client *bot.Client, guildID snowflake.ID, memberID *snowflake.ID, days int) (*discord.File, error) {
	settings, err := c.db.Guilds.GetActivitySettings(ctx, guildID, database.ActivityTypeChat)
	if err != nil {
		return nil, err
	}
	if !settings.IsEnabled {
		return nil, disgox.UserErrorf("Chat activity tracking is not enabled for this server.")
	}

	days = clampChartDays(days)
	points, err := c.db.Leaderboards.DailyPoints(ctx, guildID, memberID, database.ActivityTypeChat, days)
	if err != nil {
		return nil, err
	}

	summary, err := c.db.Leaderboards.ActivitySummary(ctx, guildID, memberID, database.ActivityTypeChat)
	if err != nil {
		return nil, err
	}

	hours, err := c.db.Leaderboards.HourlyPoints(ctx, guildID, memberID, database.ActivityTypeChat, days)
	if err != nil {
		return nil, err
	}

	var top []database.TopActivityMember
	if memberID == nil && activityChartTopMembers > 0 {
		top, err = c.db.Leaderboards.TopActivityMembers(ctx, guildID, database.ActivityTypeChat, days, activityChartTopMembers)
		if err != nil {
			return nil, err
		}
	}

	card := render.ActivityChartCard{
		Subtitle:  fmt.Sprintf("Chat Activity • Last %d Days", days),
		Stats:     chartStats(summary, memberID != nil),
		Days:      make([]render.ChartDay, len(points)),
		UpdatedAt: time.Now().UTC().Format("01/02/2006 15:04 UTC"),
	}
	for i, p := range points {
		card.Days[i] = render.ChartDay{Date: p.Day, Points: int(p.Points)}
	}
	for hour, p := range hours {
		card.Hours[hour] = int(p)
	}
	if days == 1 {
		card.Subtitle = "Chat Activity • Today"
	}

	title, iconURL := c.subject(ctx, client, guildID, memberID)
	card.Title = title
	texts := []string{title}

	var wg sync.WaitGroup
	if iconURL != "" {
		wg.Go(func() { card.Icon = c.images.Fetch(ctx, iconURL) })
	}
	// a server's chart has the server's banner across the top, like the leaderboard.
	if memberID == nil {
		if guild, ok := client.Caches.Guild(guildID); ok {
			if banner := guild.BannerURL(guildBannerOpts...); banner != nil {
				wg.Go(func() { card.Banner = c.images.Fetch(ctx, *banner) })
			}
		}
	}

	card.TopMembers = make([]render.LeaderboardRow, len(top))
	for i, m := range top {
		row, avatarURL := topMemberRow(ctx, client, guildID, m)
		row.Rank = i + 1
		card.TopMembers[i] = row
		texts = append(texts, row.Name)
		wg.Go(func() { card.TopMembers[i].Avatar = c.images.Fetch(ctx, avatarURL) })
	}

	wg.Go(func() { render.Prefetch(ctx, texts...) })
	wg.Wait()

	fonts, err := render.DefaultFonts()
	if err != nil {
		return nil, err
	}
	b, err := render.PNG(card, fonts, render.Scale)
	if err != nil {
		return nil, err
	}

	return discord.NewFile("activity-chart.png", "", bytes.NewReader(b)), nil
}

// subject returns the title and icon of a chart: the server's name and icon, or the member's
// name and avatar. Members who left the server are shown by their username, or as an unknown user
// when their account can't be found either.
func (c *activityChartCommand) subject(ctx context.Context, client *bot.Client, guildID snowflake.ID, memberID *snowflake.ID) (title string, iconURL string) {
	if memberID == nil {
		if guild, ok := client.Caches.Guild(guildID); ok {
			if icon := guild.IconURL(guildIconOpts...); icon != nil {
				iconURL = *icon
			}
			return guild.Name, iconURL
		}
		return "This Server", ""
	}

	if member, err := disgox.GetMember(client, guildID, *memberID, rest.WithCtx(ctx)); err == nil {
		return member.EffectiveName(), member.EffectiveAvatarURL(guildIconOpts...)
	}
	if user, err := client.Rest.GetUser(*memberID, rest.WithCtx(ctx)); err == nil {
		return user.EffectiveName(), user.EffectiveAvatarURL(guildIconOpts...)
	}

	unknown := discord.User{ID: *memberID, Discriminator: "0"}
	return "Unknown User", unknown.DefaultAvatarURL(guildIconOpts...)
}

// chartStats turns a summary into the chart's stat tiles. A server's tiles say how many members
// were granted points, and a member's on how many days they were.
func chartStats(summary []database.ActivityWindow, forMember bool) []render.ChartStat {
	stats := make([]render.ChartStat, len(summary))
	for i, w := range summary {
		stat := render.ChartStat{Points: int(w.Points), Label: fmt.Sprintf("Last %d Days", w.Days)}
		if w.Days == 1 {
			stat.Label = "Today"
		}

		switch {
		case !forMember:
			stat.Detail = plural(int(w.Count), "member", "members")
		case w.Days == 1 && w.Count > 0:
			stat.Detail = "Active today"
		case w.Days == 1:
			stat.Detail = "Not active today"
		default:
			stat.Detail = plural(int(w.Count), "active day", "active days")
		}

		stats[i] = stat
	}
	return stats
}

// plural is "1 member" or "1,234 members".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return render.Commas(n) + " " + many
}

// topMemberRow returns a top member's row (without its rank) and the URL of their avatar, from
// the member cache where possible. Members who left the server are shown as an unknown user with
// the default avatar for their ID, faded out, like on the leaderboard.
func topMemberRow(ctx context.Context, client *bot.Client, guildID snowflake.ID, m database.TopActivityMember) (render.LeaderboardRow, string) {
	avatarOpts := []discord.CDNOpt{discord.WithSize(64), discord.WithFormat(discord.FileFormatPNG)}
	row := render.LeaderboardRow{Value: int(m.Points)}

	member, err := disgox.GetMember(client, guildID, m.MemberID, rest.WithCtx(ctx))
	if err != nil {
		unknown := discord.User{ID: m.MemberID, Discriminator: "0"}
		row.Name, row.Left = "Unknown User", true
		return row, unknown.DefaultAvatarURL(avatarOpts...)
	}

	row.Name = member.User.Username
	return row, member.EffectiveAvatarURL(avatarOpts...)
}
