// SPDX-License-Identifier: Apache-2.0

package notify

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notices"
	"zentri.dev/zentri/server/internal/slack"
)

// Message is one notification to one recipient.
type Message struct {
	Kind domain.NoticeKind
	// UserID or SessionID names the recipient. Exactly one is set.
	UserID    uuid.UUID
	SessionID uuid.UUID
	// DedupKey folds a repeat into the session's unacked notice of the same
	// kind and key. Session messages only.
	DedupKey string
	// Payload is the notice payload. It must marshal to a JSON object.
	Payload map[string]any
	// Text is the one-line rendering every surface shows, from the notice
	// registry.
	Text string
}

// Channel delivers messages outside the coordinator, for example to Slack.
// Send must not block for long, must not retry forever, and must treat
// Message.Text and Payload as untrusted text.
type Channel interface {
	Name() string
	Send(ctx context.Context, m Message) error
}

// Batch collects the messages of one transaction attempt. Build a new one
// inside each store.InTx attempt, so a retried transaction sends nothing
// twice.
type Batch struct {
	msgs []Message
}

// User adds a message for a user.
func (b *Batch) User(userID uuid.UUID, kind domain.NoticeKind, payload map[string]any) {
	b.msgs = append(b.msgs, Message{Kind: kind, UserID: userID, Payload: payload, Text: notices.Text(kind, payload)})
}

// Session adds a message for a session.
func (b *Batch) Session(sessionID uuid.UUID, kind domain.NoticeKind, dedupKey string, payload map[string]any) {
	b.msgs = append(b.msgs, Message{Kind: kind, SessionID: sessionID, DedupKey: dedupKey, Payload: payload,
		Text: notices.Text(kind, payload)})
}

// Len is how many messages the batch holds.
func (b *Batch) Len() int {
	if b == nil {
		return 0
	}
	return len(b.msgs)
}

// Messages returns a copy of the batch's messages.
func (b *Batch) Messages() []Message {
	if b == nil {
		return nil
	}
	return append([]Message(nil), b.msgs...)
}

// Commit writes every message as an in-app notice inside tx. A user message
// to someone with a Slack link also gets a row in the Slack outbox, in the
// same transaction (ADR-0010 section 6).
func (b *Batch) Commit(ctx context.Context, tx pgx.Tx, now time.Time) error {
	for _, m := range b.msgs {
		var err error
		switch {
		case m.SessionID != uuid.Nil && m.UserID == uuid.Nil:
			err = notices.Insert(ctx, tx, now, m.SessionID, m.Kind, m.DedupKey, m.Payload)
		case m.UserID != uuid.Nil && m.SessionID == uuid.Nil:
			err = notices.InsertUser(ctx, tx, now, m.UserID, m.Kind, m.Payload)
			if err == nil {
				err = slack.EnqueueUser(ctx, tx, now, m.UserID, m.Kind, m.Text, m.Payload)
			}
		default:
			err = fmt.Errorf("notify: %s message names %v and %v, want exactly one recipient", m.Kind, m.UserID, m.SessionID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// SendTimeout bounds one channel's delivery of one message.
const SendTimeout = 5 * time.Second

// Notifier fans committed messages out to the registered channels.
type Notifier struct {
	channels []Channel
	log      *slog.Logger
	wg       sync.WaitGroup
}

// New returns a notifier. With no channels, Send does nothing.
func New(log *slog.Logger, channels ...Channel) *Notifier {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Notifier{channels: channels, log: log}
}

// Send hands every message of a committed batch to every channel, in the
// background, each under SendTimeout. Call it only after the transaction
// that committed the batch. A nil notifier or batch sends nothing.
func (n *Notifier) Send(ctx context.Context, b *Batch) {
	if n == nil || b.Len() == 0 || len(n.channels) == 0 {
		return
	}
	base := context.WithoutCancel(ctx)
	for _, ch := range n.channels {
		msgs := b.Messages()
		n.wg.Go(func() {
			for _, m := range msgs {
				ctx, cancel := context.WithTimeout(base, SendTimeout)
				err := ch.Send(ctx, m)
				cancel()
				if err != nil {
					// The error may quote the channel's response, so only its
					// type and the kind are logged.
					n.log.Warn("notify: channel send failed", "channel", ch.Name(), "kind", string(m.Kind),
						"error_type", fmt.Sprintf("%T", err))
				}
			}
		})
	}
}

// Wait blocks until every send started so far has finished. The server
// calls it on shutdown, and tests call it before they look at a channel.
func (n *Notifier) Wait() {
	if n != nil {
		n.wg.Wait()
	}
}
