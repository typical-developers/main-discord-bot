package disgox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
)

const (
	// maxMemberRequestIDs is how many user IDs Discord accepts in one Request Guild Members.
	maxMemberRequestIDs = 100

	// how long to wait for every chunk of a guild's member list.
	memberSyncTimeout = 5 * time.Minute
	// how many times a guild's member list is requested before giving up until the guild is
	// next ready, joined or available.
	memberSyncAttempts   = 3
	memberSyncRetryDelay = 30 * time.Second

	// members who joined less than this long before a sync started are never pruned by it, so a
	// member who joins while the member list is being sent isn't removed for missing from it. It
	// also covers the clock difference between Discord and the bot.
	memberSyncJoinGrace = time.Minute
)

// memberChunker keeps the member cache complete. With the GUILD_MEMBERS intent disgo keeps cached
// members up to date as they join, leave and change, but only caches the members it's sent. So
// every guild's whole member list is requested over the gateway when the guild becomes ready,
// is joined or becomes available again, and anyone cached who isn't in it is removed (the Redis
// cache outlives the bot, so it can hold members who left while it was offline).
//
// It wraps disgo's member chunking manager: chunks for requests made here are handled here, and
// everything else is passed on.
type memberChunker struct {
	bot.MemberChunkingManager

	client *bot.Client
	ctx    context.Context

	mu       sync.Mutex
	requests map[string]*memberRequest
	// the member list syncs in progress, by guild.
	syncs map[snowflake.ID]*memberSync
	// guilds whose whole member list is cached.
	synced map[snowflake.ID]struct{}
}

type memberRequest struct {
	// called with the members of each chunk, one chunk at a time.
	onMembers func([]discord.Member)
	chunks    int
	done      chan struct{}
}

type memberSync struct {
	cancel context.CancelFunc
	// members who left while the member list was being sent. A chunk sent before they left can
	// add them back to the cache after their removal.
	left map[snowflake.ID]struct{}
}

// InstallMemberChunking keeps the whole member list of every guild cached, and lets
// RequestMembers and MembersSynced be used with the client. Call it after creating the client and
// before opening the gateway. Syncs stop when ctx is done.
//
// The client needs the GUILD_MEMBERS intent and the member cache.
func InstallMemberChunking(ctx context.Context, client *bot.Client) {
	m := &memberChunker{
		MemberChunkingManager: client.MemberChunkingManager,
		client:                client,
		ctx:                   ctx,
		requests:              make(map[string]*memberRequest),
		syncs:                 make(map[snowflake.ID]*memberSync),
		synced:                make(map[snowflake.ID]struct{}),
	}
	client.MemberChunkingManager = m

	client.AddEventListeners(&events.ListenerAdapter{
		// fires for every guild the bot is in when it connects, and again after it reconnects
		// with a new session.
		OnGuildReady:     func(e *events.GuildReady) { m.startSync(e.GuildID) },
		OnGuildJoin:      func(e *events.GuildJoin) { m.startSync(e.GuildID) },
		OnGuildAvailable: func(e *events.GuildAvailable) { m.startSync(e.GuildID) },

		// disgo removes the guild's members from the cache for both of these.
		OnGuildLeave:       func(e *events.GuildLeave) { m.stopSync(e.GuildID) },
		OnGuildUnavailable: func(e *events.GuildUnavailable) { m.stopSync(e.GuildID) },

		OnGuildMemberLeave: m.memberLeft,
	})
}

func (m *memberChunker) HandleChunk(payload gateway.EventGuildMembersChunk) {
	m.mu.Lock()
	req, ok := m.requests[payload.Nonce]
	m.mu.Unlock()
	if !ok {
		m.MemberChunkingManager.HandleChunk(payload)
		return
	}

	// disgo fills in the guild ID before passing chunks on, this is just in case it stops.
	for i := range payload.Members {
		payload.Members[i].GuildID = payload.GuildID
	}

	// chunks come in one at a time from the gateway, so the cache is written outside the lock
	// without chunks of the same request racing each other.
	for _, member := range payload.Members {
		m.client.Caches.AddMember(member)
	}
	req.onMembers(payload.Members)

	m.mu.Lock()
	defer m.mu.Unlock()

	// the request was cancelled while the chunk was handled.
	if m.requests[payload.Nonce] != req {
		return
	}

	req.chunks++
	if req.chunks >= max(payload.ChunkCount, 1) {
		delete(m.requests, payload.Nonce)
		close(req.done)
	}
}

// request sends a Request Guild Members and waits for every chunk of the response. onMembers is
// called with each chunk's members as they come in, and the members are added to the cache.
func (m *memberChunker) request(ctx context.Context, data gateway.MessageDataRequestGuildMembers, onMembers func([]discord.Member)) error {
	shard, err := m.client.Shard(data.GuildID)
	if err != nil {
		return err
	}

	nonce, err := newNonce()
	if err != nil {
		return err
	}
	data.Nonce = nonce

	req := &memberRequest{onMembers: onMembers, done: make(chan struct{})}
	m.mu.Lock()
	m.requests[nonce] = req
	m.mu.Unlock()

	if err := shard.Send(ctx, gateway.OpcodeRequestGuildMembers, data); err != nil {
		m.forget(nonce)
		return err
	}

	select {
	case <-req.done:
		return nil
	case <-ctx.Done():
		m.forget(nonce)
		return ctx.Err()
	}
}

func (m *memberChunker) forget(nonce string) {
	m.mu.Lock()
	delete(m.requests, nonce)
	m.mu.Unlock()
}

// startSync requests the guild's whole member list, replacing any sync of it already running.
func (m *memberChunker) startSync(guildID snowflake.ID) {
	ctx, cancel := context.WithCancel(m.ctx)
	s := &memberSync{cancel: cancel, left: make(map[snowflake.ID]struct{})}

	m.mu.Lock()
	if old, ok := m.syncs[guildID]; ok {
		old.cancel()
	}
	m.syncs[guildID] = s
	delete(m.synced, guildID)
	m.mu.Unlock()

	go m.runSync(ctx, guildID, s)
}

// stopSync cancels any sync of the guild and marks its member list as no longer cached.
func (m *memberChunker) stopSync(guildID snowflake.ID) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if s, ok := m.syncs[guildID]; ok {
		s.cancel()
		delete(m.syncs, guildID)
	}
	delete(m.synced, guildID)
}

func (m *memberChunker) memberLeft(e *events.GuildMemberLeave) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if s, ok := m.syncs[e.GuildID]; ok {
		s.left[e.User.ID] = struct{}{}
	}
}

func (m *memberChunker) runSync(ctx context.Context, guildID snowflake.ID, s *memberSync) {
	defer func() {
		s.cancel()
		m.mu.Lock()
		if m.syncs[guildID] == s {
			delete(m.syncs, guildID)
		}
		m.mu.Unlock()
	}()

	log := slog.With(slog.String("guild_id", guildID.String()))

	for attempt := 1; ; attempt++ {
		started := time.Now()
		count, err := m.sync(ctx, guildID, s)
		if err == nil {
			log.Info("cached guild members", slog.Int("count", count), slog.Duration("took", time.Since(started)))
			return
		}

		// replaced by a newer sync, the guild was left or the bot is shutting down.
		if ctx.Err() != nil {
			return
		}

		if attempt == memberSyncAttempts {
			log.Error("failed to cache guild members, giving up", slog.Int("attempts", attempt), slog.Any("err", err))
			return
		}

		log.Warn("failed to cache guild members, retrying", slog.Int("attempt", attempt), slog.Any("err", err))
		select {
		case <-time.After(memberSyncRetryDelay):
		case <-ctx.Done():
			return
		}
	}
}

// sync requests the guild's whole member list, then removes everyone cached who isn't in it.
// It returns how many members the guild has.
func (m *memberChunker) sync(ctx context.Context, guildID snowflake.ID, s *memberSync) (int, error) {
	cutoff := time.Now().Add(-memberSyncJoinGrace)

	reqCtx, cancel := context.WithTimeout(ctx, memberSyncTimeout)
	defer cancel()

	// an empty query with a limit of 0 asks for every member.
	query, limit := "", 0
	seen := make(map[snowflake.ID]struct{})
	err := m.request(reqCtx, gateway.MessageDataRequestGuildMembers{
		GuildID: guildID,
		Query:   &query,
		Limit:   &limit,
	}, func(members []discord.Member) {
		for _, member := range members {
			seen[member.User.ID] = struct{}{}
		}
	})
	if err != nil {
		return 0, err
	}

	m.mu.Lock()
	if m.syncs[guildID] != s {
		m.mu.Unlock()
		return 0, context.Canceled
	}
	left := make(map[snowflake.ID]struct{}, len(s.left))
	for id := range s.left {
		left[id] = struct{}{}
	}
	m.mu.Unlock()

	m.client.Caches.MemberCache().GroupRemoveIf(guildID, func(_ snowflake.ID, member discord.Member) bool {
		// they joined after the member list was requested, so they're not missing from it.
		if member.JoinedAt != nil && !member.JoinedAt.Before(cutoff) {
			return false
		}

		_, inGuild := seen[member.User.ID]
		_, leftDuringSync := left[member.User.ID]
		return !inGuild || leftDuringSync
	})

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.syncs[guildID] != s {
		return 0, context.Canceled
	}
	m.synced[guildID] = struct{}{}

	return len(seen), nil
}

func chunkerOf(client *bot.Client) (*memberChunker, error) {
	m, ok := client.MemberChunkingManager.(*memberChunker)
	if !ok {
		return nil, errors.New("disgox: member chunking is not installed on the client")
	}
	return m, nil
}

// MembersSynced reports whether the guild's whole member list is cached. When it is, anyone who
// isn't cached isn't in the guild. It's false until the first sync of the guild finishes, and
// while it's being synced again.
//
// InstallMemberChunking must have been called on the client first, otherwise it's always false.
func MembersSynced(client *bot.Client, guildID snowflake.ID) bool {
	m, err := chunkerOf(client)
	if err != nil {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	_, ok := m.synced[guildID]
	return ok
}

// RequestMembers fetches the members of a guild with the given user IDs in bulk over the gateway,
// in requests of up to 100 IDs. Only users who are in the guild are returned: anyone who isn't is
// left out. Members found are added to the cache.
//
// InstallMemberChunking must have been called on the client first.
func RequestMembers(ctx context.Context, client *bot.Client, guildID snowflake.ID, userIDs []snowflake.ID) ([]discord.Member, error) {
	m, err := chunkerOf(client)
	if err != nil {
		return nil, err
	}

	if len(userIDs) == 0 {
		return nil, nil
	}

	members := make([]discord.Member, 0, len(userIDs))
	for ids := range slices.Chunk(userIDs, maxMemberRequestIDs) {
		limit := len(ids)
		err := m.request(ctx, gateway.MessageDataRequestGuildMembers{
			GuildID: guildID,
			Limit:   &limit,
			UserIDs: ids,
		}, func(found []discord.Member) {
			members = append(members, found...)
		})
		if err != nil {
			return nil, err
		}
	}

	return members, nil
}

// newNonce returns a random nonce, 32 characters long: the most Discord echoes back.
func newNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
