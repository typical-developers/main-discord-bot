package database

import (
	"context"
	"time"

	"github.com/disgoorg/snowflake/v2"
	"github.com/typical-developers/main-discord-bot/internal/database/gen"
)

// MaxDailyPointsDays is the most days DailyPoints returns.
const MaxDailyPointsDays = 366

// DailyPoints is the points granted on one day (UTC).
type DailyPoints struct {
	// Day is the start of the day, in UTC.
	Day    time.Time
	Points int32
}

// DailyPoints returns the activity points granted in a guild on each of the last days days (UTC),
// oldest first, ending with today. When memberID isn't nil, only the points granted to that member
// are counted. Days without any points are included with 0.
//
// Points are only counted in this guild, not in guilds linked to it, the same as the daily,
// weekly, monthly and yearly leaderboards. They come from the activity grant log, so days from
// before it was added are 0.
func (l *leaderboards) DailyPoints(ctx context.Context, guildID snowflake.ID, memberID *snowflake.ID, activityType ActivityType, days int) ([]DailyPoints, error) {
	if !activityType.Valid() {
		return nil, ErrInvalidActivityType
	}
	days = max(1, min(days, MaxDailyPointsDays))

	byDay := make(map[int64]int32, days)
	if memberID != nil {
		rows, err := l.db.queries.GetMemberDailyActivityPoints(ctx, l.db.dbtx, gen.GetMemberDailyActivityPointsParams{
			GuildID:   guildID,
			GrantType: string(activityType),
			Days:      int32(days),
			MemberID:  *memberID,
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			byDay[row.Day] = row.Points
		}
	} else {
		rows, err := l.db.queries.GetDailyActivityPoints(ctx, l.db.dbtx, gen.GetDailyActivityPointsParams{
			GuildID:   guildID,
			GrantType: string(activityType),
			Days:      int32(days),
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			byDay[row.Day] = row.Points
		}
	}

	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	points := make([]DailyPoints, days)
	for i := range points {
		day := today.AddDate(0, 0, i-days+1)
		points[i] = DailyPoints{Day: day, Points: byDay[day.Unix()]}
	}

	return points, nil
}

// ActivityWindow is the activity over a number of days, ending with today (UTC).
type ActivityWindow struct {
	Days   int
	Points int32
	// Count is how many members were granted points in a guild's summary, or on how many days
	// the member was granted points in a member's.
	Count int32
}

// ActivitySummary returns the activity points granted in a guild today (UTC) and over the last 7
// and 30 days, in that order. When memberID isn't nil, only the points granted to that member
// are counted, and each window's Count is how many days they were granted points on instead of
// how many members were.
//
// Like DailyPoints, only this guild is counted, from the activity grant log.
func (l *leaderboards) ActivitySummary(ctx context.Context, guildID snowflake.ID, memberID *snowflake.ID, activityType ActivityType) ([]ActivityWindow, error) {
	if !activityType.Valid() {
		return nil, ErrInvalidActivityType
	}

	if memberID != nil {
		row, err := l.db.queries.GetMemberActivitySummary(ctx, l.db.dbtx, gen.GetMemberActivitySummaryParams{
			GuildID:   guildID,
			GrantType: string(activityType),
			MemberID:  *memberID,
		})
		if err != nil {
			return nil, err
		}

		return []ActivityWindow{
			{Days: 1, Points: row.Points1d, Count: row.Days1d},
			{Days: 7, Points: row.Points7d, Count: row.Days7d},
			{Days: 30, Points: row.Points30d, Count: row.Days30d},
		}, nil
	}

	row, err := l.db.queries.GetActivitySummary(ctx, l.db.dbtx, gen.GetActivitySummaryParams{
		GuildID:   guildID,
		GrantType: string(activityType),
	})
	if err != nil {
		return nil, err
	}

	return []ActivityWindow{
		{Days: 1, Points: row.Points1d, Count: row.Members1d},
		{Days: 7, Points: row.Points7d, Count: row.Members7d},
		{Days: 30, Points: row.Points30d, Count: row.Members30d},
	}, nil
}

// TopActivityMember is a member and the points they were granted.
type TopActivityMember struct {
	MemberID snowflake.ID
	Points   int32
}

// TopActivityMembers returns up to limit members granted the most activity points in a guild over
// the last days days (UTC), today included, most first.
//
// Like DailyPoints, only this guild is counted, from the activity grant log.
func (l *leaderboards) TopActivityMembers(ctx context.Context, guildID snowflake.ID, activityType ActivityType, days, limit int) ([]TopActivityMember, error) {
	if !activityType.Valid() {
		return nil, ErrInvalidActivityType
	}
	days = max(1, min(days, MaxDailyPointsDays))

	rows, err := l.db.queries.GetTopActivityMembers(ctx, l.db.dbtx, gen.GetTopActivityMembersParams{
		GuildID:    guildID,
		GrantType:  string(activityType),
		Days:       int32(days),
		MaxMembers: int32(limit),
	})
	if err != nil {
		return nil, err
	}

	members := make([]TopActivityMember, len(rows))
	for i, row := range rows {
		members[i] = TopActivityMember{MemberID: row.MemberID, Points: row.Points}
	}

	return members, nil
}

// HourlyPoints returns the activity points granted in a guild in each hour of the day (UTC, index
// 0 is midnight to 1am) over the last days days, today included. When memberID isn't nil, only the
// points granted to that member are counted.
//
// Like DailyPoints, only this guild is counted, from the activity grant log.
func (l *leaderboards) HourlyPoints(ctx context.Context, guildID snowflake.ID, memberID *snowflake.ID, activityType ActivityType, days int) ([24]int32, error) {
	var hours [24]int32
	if !activityType.Valid() {
		return hours, ErrInvalidActivityType
	}
	days = max(1, min(days, MaxDailyPointsDays))

	add := func(hour, points int32) {
		if hour >= 0 && hour < 24 {
			hours[hour] = points
		}
	}

	if memberID != nil {
		rows, err := l.db.queries.GetMemberHourlyActivityPoints(ctx, l.db.dbtx, gen.GetMemberHourlyActivityPointsParams{
			GuildID:   guildID,
			GrantType: string(activityType),
			Days:      int32(days),
			MemberID:  *memberID,
		})
		if err != nil {
			return hours, err
		}
		for _, row := range rows {
			add(row.Hour, row.Points)
		}
		return hours, nil
	}

	rows, err := l.db.queries.GetHourlyActivityPoints(ctx, l.db.dbtx, gen.GetHourlyActivityPointsParams{
		GuildID:   guildID,
		GrantType: string(activityType),
		Days:      int32(days),
	})
	if err != nil {
		return hours, err
	}
	for _, row := range rows {
		add(row.Hour, row.Points)
	}
	return hours, nil
}
