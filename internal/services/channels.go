package services

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Channel selection.
//
// A campaign targets a channel, and "both" means each contact is reached on the
// one they can actually receive, not both. Texting someone who is on Telegram
// and then messaging them again on Telegram is duplicate contact; the point of
// offering two channels is to reach each person once, on the better one.

// Campaign channels.
const (
	ChannelSMS      = "sms"
	ChannelTelegram = "telegram"
	ChannelBoth     = "both"
)

// NormaliseChannel maps user input to a channel, defaulting to SMS.
func NormaliseChannel(s string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", ChannelSMS, "s", "text", "message":
		return ChannelSMS, nil
	case ChannelTelegram, "t", "dm", "telegram dm":
		return ChannelTelegram, nil
	case ChannelBoth, "all", "b":
		return ChannelBoth, nil
	default:
		return "", fmt.Errorf("unknown channel %q; use sms, telegram or both", s)
	}
}

// ChannelForRecipient decides how one contact should be reached.
//
// For "both", a contact reachable on Telegram is messaged there and NOT by SMS:
// they are the same person, and sending both is duplicate contact that burns the
// allowance and trains people to ignore the sender. Someone who has not linked
// Telegram falls back to SMS, which is why the fallback exists.
func ChannelForRecipient(campaignChannel string, onTelegram bool) string {
	switch campaignChannel {
	case ChannelTelegram:
		return ChannelTelegram
	case ChannelBoth:
		if onTelegram {
			return ChannelTelegram
		}
		return ChannelSMS
	default:
		return ChannelSMS
	}
}

// RecipientRoute is how one claimed recipient will be reached.
type RecipientRoute struct {
	Channel string
	// TelegramChatID is set when the channel is Telegram.
	TelegramChatID int64
	// PhotoURL is the product image for a Telegram message, empty otherwise.
	PhotoURL string
	// InviteEligible means the contact can be reached by SMS and has no linked
	// Telegram account. The sender fills InviteLink for these recipients only.
	InviteEligible bool
	// InviteLink is the t.me deep link appended to an SMS. It is built by the
	// sender because only it knows the bot's username.
	InviteLink string
}

// RouteRecipients maps claimed campaign recipients onto channels.
//
// The Telegram chat ids and invite history are loaded in one query for the whole
// batch rather than per recipient: a campaign of five thousand recipients is a
// few hundred contacts, and a query per recipient would be thousands of round
// trips.
//
// An SMS recipient with no linked Telegram account is marked InviteEligible when
// it has consented to SMS and has not been invited since inviteCutoff. A zero
// cutoff means the contact has never been invited or the cooldown is disabled.
func (c *SupabaseClient) RouteRecipients(ctx context.Context, campaignID, companyID, channel string, recipients []CampaignMessage, inviteCutoff time.Time) (map[string]RecipientRoute, error) {
	routes := map[string]RecipientRoute{}
	if len(recipients) == 0 {
		return routes, nil
	}

	buyerIDs := make([]string, 0, len(recipients))
	seen := map[string]bool{}
	for i := range recipients {
		id := recipients[i].BuyerID
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		buyerIDs = append(buyerIDs, id)
	}

	chatByBuyer := map[string]int64{}
	inviteByBuyer := map[string]bool{}
	if len(buyerIDs) > 0 {
		// Every row is read, not only linked ones: an invite is for exactly the
		// contacts that are not linked yet.
		rows, err := c.pool.Query(ctx, `
			SELECT id::text, COALESCE(telegram_chat_id, 0),
			       telegram_invited_at, opt_in, telegram_opt_in
			  FROM buyers
			 WHERE id = ANY($1::uuid[])
		`, buyerIDs)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		for rows.Next() {
			var (
				id        string
				chatID    int64
				invitedAt *time.Time
				optIn     bool
				tgOptIn   bool
			)
			if err := rows.Scan(&id, &chatID, &invitedAt, &optIn, &tgOptIn); err != nil {
				return nil, err
			}
			// A chat id without Telegram consent must not be used: consent is
			// per channel, and the SMS opt-in does not imply the Telegram one.
			if chatID != 0 && optIn && tgOptIn {
				chatByBuyer[id] = chatID
			}
			// Consent is the SMS opt-in, which is what allows the message that
			// carries the link. A contact who already has a chat is never
			// invited again, and a recently invited one waits out the cooldown.
			eligible := chatID == 0 && optIn
			if eligible && !inviteCutoff.IsZero() && invitedAt != nil && !invitedAt.Before(inviteCutoff) {
				eligible = false
			}
			inviteByBuyer[id] = eligible
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	for i := range recipients {
		buyerID := recipients[i].BuyerID
		route := RecipientRoute{Channel: ChannelForRecipient(channel, chatByBuyer[buyerID] > 0)}
		if route.Channel == ChannelTelegram {
			route.TelegramChatID = chatByBuyer[buyerID]
		} else {
			route.InviteEligible = inviteByBuyer[buyerID]
		}
		routes[recipients[i].PhoneNumber] = route
	}
	return routes, nil
}

// MarkTelegramInvited records that an SMS carrying a Telegram invite was
// delivered, so the cooldown applies to the next campaign.
func (c *SupabaseClient) MarkTelegramInvited(ctx context.Context, campaignID, phone string) error {
	_, err := c.pool.Exec(ctx, `
		UPDATE buyers b
		   SET telegram_invited_at = now()
		  FROM campaigns c
		 WHERE c.id = $1
		   AND b.company_id = c.company_id
		   AND b.phone_number = $2
	`, campaignID, phone)
	return err
}

// TelegramProductImageKey returns the R2 object key of a campaign's product
// image, or "" when none is on file.
//
// It returns the key rather than a URL because only the R2 client can turn a
// key into a public URL, and the caller is the one that holds the client.
//
// Telegram fetches an image by URL, so it has to be publicly reachable. A
// licence's private presigned link deliberately does not qualify, and that
// distinction is the point: catalogue imagery is public, documents are not.
func (c *SupabaseClient) TelegramProductImageKey(ctx context.Context, companyID string, medicineIDs []string) (string, error) {
	if len(medicineIDs) == 0 {
		return "", nil
	}

	var objectKey *string
	err := c.pool.QueryRow(ctx, `
		SELECT md.object_key
		  FROM medicines m
		  JOIN media md ON md.id = m.image_media_id
		 WHERE m.id = ANY($1::uuid[])
		   AND ($2 = '' OR m.company_id::text = $2)
		 ORDER BY md.created_at
		 LIMIT 1
	`, medicineIDs, companyID).Scan(&objectKey)
	if err != nil {
		// No image is a normal outcome, not a failure: a direct message with no
		// photo is still a valid message.
		return "", nil
	}
	if objectKey == nil {
		return "", nil
	}
	return *objectKey, nil
}

// TelegramMessageFor builds the direct message for one recipient.
func TelegramMessageFor(chatID int64, phone, caption, photoURL string) TelegramMessage {
	return TelegramMessage{
		ChatID:   chatID,
		PhotoURL: photoURL,
		Caption:  caption,
		Buttons:  LeadActions(phone),
	}
}

// DeferForQuietHours holds a campaign back until the organisation's allowed
// window opens.
//
// A campaign sent at three in the morning reaches a pharmacy owner who is
// asleep, who sees the number on their screen and does not recognise it. That
// single message does more damage than the campaign achieves.
func (c *SupabaseClient) DeferForQuietHours(ctx context.Context, policy *SendPolicy, campaignID string, now time.Time) (deferred bool, resumesAt time.Time, err error) {
	if policy == nil {
		return false, time.Time{}, nil
	}
	allowed, err := policy.WithinQuietHours(now)
	if err != nil || allowed {
		return false, time.Time{}, err
	}

	_, active := policy.QuietWindow(now)
	if !active {
		return false, time.Time{}, nil
	}

	resume, _ := policy.QuietWindow(now)
	if resume.IsZero() {
		return false, time.Time{}, nil
	}

	if err := c.DeferCampaign(ctx, campaignID, time.Until(resume)); err != nil {
		return false, time.Time{}, err
	}
	return true, resume, nil
}

// CampaignChannel returns a campaign's delivery channel, defaulting to SMS.
func (c *SupabaseClient) CampaignChannel(ctx context.Context, campaignID string) (string, error) {
	var channel string
	err := c.pool.QueryRow(ctx,
		`SELECT COALESCE(channel, 'sms') FROM campaigns WHERE id = $1`, campaignID).Scan(&channel)
	if err != nil {
		return ChannelSMS, err
	}
	if _, err := NormaliseChannel(channel); err != nil {
		return ChannelSMS, nil
	}
	return channel, nil
}

func (c *SupabaseClient) campaignMedicineIDs(ctx context.Context, campaignID string) ([]string, error) {
	var ids []string
	err := c.pool.QueryRow(ctx,
		`SELECT medicine_ids FROM campaigns WHERE id = $1`, campaignID).Scan(&ids)
	if err != nil {
		return nil, err
	}
	return ids, nil
}
