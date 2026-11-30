package disgox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"sync"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/snowflake/v2"
)

// maxMemberRequestIDs is how many user IDs Discord accepts in one Request Guild Members.
const maxMemberRequestIDs = 100

// memberRequests wraps disgo's member chunking manager so members can be requested by ID over the
// gateway without the privileged GUILD_MEMBERS intent. Discord only needs that intent to request a
// guild's whole member list, but disgo's RequestMembers checks for it on every request.
//
// Chunks for requests made with RequestMembers are handled here; everything else is passed on to
// disgo's manager.
type memberRequests struct {
	bot.MemberChunkingManager

	client *bot.Client

	mu       sync.Mutex
	requests map[string]*memberRequest
}

type memberRequest struct {
	members []discord.Member
	chunks  int
	done    chan struct{}
}

// InstallMemberRequests lets RequestMembers be used with the client. Call it after creating the
// client and before opening the gateway.
func InstallMemberRequests(client *bot.Client) {
	client.MemberChunkingManager = &memberRequests{
		MemberChunkingManager: client.MemberChunkingManager,
		client:                client,
		requests:              make(map[string]*memberRequest),
	}
}

func (m *memberRequests) HandleChunk(payload gateway.EventGuildMembersChunk) {
	m.mu.Lock()
	req, ok := m.requests[payload.Nonce]
	if !ok {
		m.mu.Unlock()
		m.MemberChunkingManager.HandleChunk(payload)
		return
	}

	for _, member := range payload.Members {
		member.GuildID = payload.GuildID
		req.members = append(req.members, member)
	}

	// requests by ID are answered in a single chunk, but the count is followed anyway.
	req.chunks++
	if req.chunks >= max(payload.ChunkCount, 1) {
		delete(m.requests, payload.Nonce)
		close(req.done)
	}
	m.mu.Unlock()

	for _, member := range payload.Members {
		member.GuildID = payload.GuildID
		m.client.Caches.AddMember(member)
	}
}

// RequestMembers fetches the members of a guild with the given user IDs in bulk over the gateway,
// in requests of up to 100 IDs. Only users who are in the guild are returned: anyone who isn't is
// left out. Members found are added to the cache.
//
// InstallMemberRequests must have been called on the client first.
func RequestMembers(ctx context.Context, client *bot.Client, guildID snowflake.ID, userIDs []snowflake.ID) ([]discord.Member, error) {
	m, ok := client.MemberChunkingManager.(*memberRequests)
	if !ok {
		return nil, errors.New("disgox: member requests are not installed on the client")
	}

	if len(userIDs) == 0 {
		return nil, nil
	}

	shard, err := client.Shard(guildID)
	if err != nil {
		return nil, err
	}

	members := make([]discord.Member, 0, len(userIDs))
	for ids := range slices.Chunk(userIDs, maxMemberRequestIDs) {
		found, err := m.request(ctx, shard, guildID, ids)
		if err != nil {
			return nil, err
		}
		members = append(members, found...)
	}

	return members, nil
}

func (m *memberRequests) request(ctx context.Context, shard gateway.Gateway, guildID snowflake.ID, userIDs []snowflake.ID) ([]discord.Member, error) {
	nonce, err := newNonce()
	if err != nil {
		return nil, err
	}

	req := &memberRequest{done: make(chan struct{})}
	m.mu.Lock()
	m.requests[nonce] = req
	m.mu.Unlock()

	limit := len(userIDs)
	err = shard.Send(ctx, gateway.OpcodeRequestGuildMembers, gateway.MessageDataRequestGuildMembers{
		GuildID: guildID,
		Limit:   &limit,
		UserIDs: userIDs,
		Nonce:   nonce,
	})
	if err != nil {
		m.forget(nonce)
		return nil, err
	}

	select {
	case <-req.done:
		return req.members, nil
	case <-ctx.Done():
		m.forget(nonce)
		return nil, ctx.Err()
	}
}

func (m *memberRequests) forget(nonce string) {
	m.mu.Lock()
	delete(m.requests, nonce)
	m.mu.Unlock()
}

// newNonce returns a random nonce, 32 characters long: the most Discord echoes back.
func newNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
