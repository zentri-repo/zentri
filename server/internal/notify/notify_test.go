// SPDX-License-Identifier: Apache-2.0

package notify_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"zentri.dev/zentri/server/internal/domain"
	"zentri.dev/zentri/server/internal/notify"
)

type recorder struct {
	mu   sync.Mutex
	got  []notify.Message
	fail bool
}

func (r *recorder) Name() string { return "recorder" }

func (r *recorder) Send(_ context.Context, m notify.Message) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, m)
	if r.fail {
		return errors.New("down")
	}
	return nil
}

func TestSendFansOutRenderedMessages(t *testing.T) {
	ok, down := &recorder{}, &recorder{fail: true}
	n := notify.New(nil, ok, down)
	var b notify.Batch
	user, sess := uuid.New(), uuid.New()
	b.User(user, domain.NoticeQuestionAsked, map[string]any{"question_id": "q1", "question": "Which currency?", "by": "ben"})
	b.Session(sess, domain.NoticeQuestionAnswered, "", map[string]any{"question_id": "q1", "answer": "EUR", "by": "maria"})

	n.Send(context.Background(), &b)
	n.Wait()

	for _, r := range []*recorder{ok, down} {
		if len(r.got) != 2 {
			t.Fatalf("channel got %d messages, want 2", len(r.got))
		}
	}
	if m := ok.got[0]; m.UserID != user || m.Text != "Question q1 from @ben's session: Which currency?" {
		t.Errorf("first message = %+v", m)
	}
	if m := ok.got[1]; m.SessionID != sess || m.Text != "@maria answered question q1: EUR" {
		t.Errorf("second message = %+v", m)
	}
}

func TestSendWithoutChannelsOrBatchDoesNothing(t *testing.T) {
	var nilNotifier *notify.Notifier
	nilNotifier.Send(context.Background(), &notify.Batch{})
	nilNotifier.Wait()
	notify.New(nil).Send(context.Background(), nil)
}
