package services

import (
	"context"
	"errors"
	"fmt"
	"log"
)

// ChannelTarget is the destination of a channel post.
//
// ID is empty when the channel is configured only through TELEGRAM_CHANNEL_ID
// and has not been seen before; SaveChannelPost creates the row then.
type ChannelTarget struct {
	ID        string
	CompanyID string
	ChatID    int64
	Title     string
}

// ResolveChannel finds the channel to post to. A configured numeric id wins
// over a stored channel, so an operator can move the destination by changing
// the environment without editing rows.
func (c *SupabaseClient) ResolveChannel(ctx context.Context, companyID string, configuredChatID int64) (*ChannelTarget, error) {
	if configuredChatID != 0 {
		var t ChannelTarget
		err := c.pool.QueryRow(ctx, `
			SELECT id::text, company_id::text, chat_id, COALESCE(title,'')
			  FROM telegram_channels
			 WHERE chat_id = $1
		`, configuredChatID).Scan(&t.ID, &t.CompanyID, &t.ChatID, &t.Title)
		if err == nil {
			return &t, nil
		}
		if !errors.Is(err, errNoRowsSentinel) {
			return nil, err
		}
		// Not stored yet. The first successful post records it.
		return &ChannelTarget{CompanyID: companyID, ChatID: configuredChatID}, nil
	}

	var t ChannelTarget
	err := c.pool.QueryRow(ctx, `
		SELECT id::text, company_id::text, chat_id, COALESCE(title,'')
		  FROM telegram_channels
		 WHERE company_id = $1 AND active = true
		 ORDER BY created_at ASC
		 LIMIT 1
	`, companyID).Scan(&t.ID, &t.CompanyID, &t.ChatID, &t.Title)
	if errors.Is(err, errNoRowsSentinel) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// SaveChannelPost records a post after Telegram accepted it, creating the
// channel row on first use. The two writes share a transaction so a post that
// exists in the channel always has a row here.
func (c *SupabaseClient) SaveChannelPost(ctx context.Context, companyID string, chatID int64, title string,
	medicineIDs []string, body string, telegramMessageID int, postedBy int64) (string, error) {
	if medicineIDs == nil {
		// The column is NOT NULL; a text-only post still records an empty set.
		medicineIDs = []string{}
	}

	tx, err := c.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	var channelID string
	err = tx.QueryRow(ctx, `
		INSERT INTO telegram_channels (company_id, chat_id, title, active)
		VALUES ($1, $2, $3, true)
		ON CONFLICT (chat_id) DO UPDATE
		   SET company_id = EXCLUDED.company_id,
		       title = EXCLUDED.title,
		       active = true
		RETURNING id::text
	`, companyID, chatID, title).Scan(&channelID)
	if err != nil {
		return "", err
	}

	var postID string
	err = tx.QueryRow(ctx, `
		INSERT INTO channel_posts
		       (channel_id, company_id, medicine_ids, body, telegram_message_id, posted_at, posted_by)
		VALUES ($1, $2, $3, $4, $5, now(), $6)
		RETURNING id::text
	`, channelID, companyID, medicineIDs, body, telegramMessageID, postedBy).Scan(&postID)
	if err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return postID, nil
}

// ChannelPoster publishes an approved-product post to the operator's channel.
type ChannelPoster struct {
	supabase *SupabaseClient
	telegram *TelegramSender
}

func NewChannelPoster(supabase *SupabaseClient, telegram *TelegramSender) *ChannelPoster {
	return &ChannelPoster{supabase: supabase, telegram: telegram}
}

// Validate calls getChat so an unreachable channel is caught before the
// operator composes anything. It returns the channel title for the preview.
func (p *ChannelPoster) Validate(ctx context.Context, chatID int64) (string, error) {
	if p.telegram == nil {
		return "", fmt.Errorf("telegram is not available")
	}
	return p.telegram.ChannelTitle(ctx, chatID)
}

// Post sends the body and records the result. A send failure changes nothing;
// a database failure after a successful send is reported with the message id
// so the operator knows the post is live.
func (p *ChannelPoster) Post(ctx context.Context, target ChannelTarget, medicineIDs []string,
	body string, postedBy int64) (int, string, error) {
	messageID, err := p.telegram.SendChannelPost(ctx, target.ChatID, body)
	if err != nil {
		return 0, "", err
	}
	log.Printf("channel post: %d product(s) to chat %d (message %d)",
		len(medicineIDs), target.ChatID, messageID)
	postID, err := p.supabase.SaveChannelPost(ctx, target.CompanyID, target.ChatID, target.Title,
		medicineIDs, body, messageID, postedBy)
	if err != nil {
		return messageID, "", err
	}
	return messageID, postID, nil
}
