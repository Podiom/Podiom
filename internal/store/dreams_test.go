package store

import (
	"context"
	"testing"
)

func TestUndreamedSessionsRequireAssistantReply(t *testing.T) {
	for _, kind := range []MessageKind{KindError, KindReasoning, KindNarration} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			db, sessionID := newAnswerTestSession(t)
			if _, err := db.AppendMessages(ctx, sessionID, []Message{
				{Role: RoleUser, Content: "hello"},
				{Role: RoleAssistant, Kind: kind, Content: "no answer yet"},
			}); err != nil {
				t.Fatal(err)
			}

			checkPending := func(want int) {
				t.Helper()
				count, err := db.CountUndreamedSessions(ctx, "jared")
				if err != nil {
					t.Fatal(err)
				}
				sessions, err := db.ListUndreamedSessions(ctx, "jared")
				if err != nil {
					t.Fatal(err)
				}
				if count != want || len(sessions) != want {
					t.Errorf("undreamed count = %d, listed = %d, want %d", count, len(sessions), want)
				}
			}

			checkPending(0)
			if _, err := db.AppendMessages(ctx, sessionID, []Message{
				{Role: RoleAssistant, Kind: KindMessage, Content: "hello back"},
			}); err != nil {
				t.Fatal(err)
			}
			checkPending(1)
		})
	}
}
