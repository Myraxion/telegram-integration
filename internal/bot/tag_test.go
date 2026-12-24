package bot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/usememos/memogram/internal/memosapi"
)

func TestReplyTargetMemo(t *testing.T) {
	botUser := &models.User{ID: 99, IsBot: true}
	humanUser := &models.User{ID: 1, IsBot: false}

	for _, tc := range []struct {
		name   string
		msg    models.Message
		want   string
		wantOK bool
	}{
		{
			name:   "saved confirmation",
			msg:    models.Message{ReplyToMessage: &models.Message{From: botUser, Text: "Content saved as PRIVATE with [memos/abc123](http://example.com/memos/abc123)"}},
			want:   "memos/abc123",
			wantOK: true,
		},
		{
			name:   "updated and pinned confirmation",
			msg:    models.Message{ReplyToMessage: &models.Message{From: botUser, Text: "Memo updated as PUBLIC with memos/xyz-9 📌"}},
			want:   "memos/xyz-9",
			wantOK: true,
		},
		{
			name:   "attachment failed confirmation",
			msg:    models.Message{ReplyToMessage: &models.Message{From: botUser, Text: "Memo saved, but the attachment failed to upload. memos/att1"}},
			want:   "memos/att1",
			wantOK: true,
		},
		{
			name:   "tag added confirmation",
			msg:    models.Message{ReplyToMessage: &models.Message{From: botUser, Text: "Tags added (#ai) to [memos/tag1](http://example.com/memos/tag1)"}},
			want:   "memos/tag1",
			wantOK: true,
		},
		{
			name:   "non-bot reply",
			msg:    models.Message{ReplyToMessage: &models.Message{From: humanUser, Text: "Content saved as PRIVATE with memos/abc123"}},
			wantOK: false,
		},
		{
			name:   "nil reply",
			msg:    models.Message{},
			wantOK: false,
		},
		{
			name:   "bot message without memo name",
			msg:    models.Message{ReplyToMessage: &models.Message{From: botUser, Text: "Hello there!"}},
			wantOK: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := replyTargetMemo(&tc.msg)
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("got (%q, %v), want (%q, %v)", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestParseReplyTags(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want []string
	}{
		{"with hash", "#a #b", []string{"#a", "#b"}},
		{"without hash", "a b", []string{"#a", "#b"}},
		{"comma separated", "a,b, #c", []string{"#a", "#b", "#c"}},
		{"chinese comma separated", "读书，#笔记,ai", []string{"#读书", "#笔记", "#ai"}},
		{"hierarchical tag", "work/go #life/notes", []string{"#work/go", "#life/notes"}},
		{"duplicates preserve order", "#a b a #c #b", []string{"#a", "#b", "#c"}},
		{"empty and hashes only", "  ### , ， #  ", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := parseReplyTags(tc.text)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAppendTags(t *testing.T) {
	for _, tc := range []struct {
		name         string
		content      string
		existingTags []string
		newTags      []string
		wantContent  string
		wantAdded    []string
	}{
		{
			name:        "append to plain text line",
			content:     "hello world",
			newTags:     []string{"#reading", "#ai"},
			wantContent: "hello world\n #reading #ai",
			wantAdded:   []string{"#reading", "#ai"},
		},
		{
			name:         "append to existing tag line",
			content:      "hello world\n#telegram #inbox",
			existingTags: []string{"telegram", "inbox"},
			newTags:      []string{"#reading", "#ai"},
			wantContent:  "hello world\n#telegram #inbox #reading #ai",
			wantAdded:    []string{"#reading", "#ai"},
		},
		{
			name:         "append to existing indented tag line",
			content:      "hello\n #telegram #inbox",
			existingTags: []string{"telegram", "inbox"},
			newTags:      []string{"#reading"},
			wantContent:  "hello\n #telegram #inbox #reading",
			wantAdded:    []string{"#reading"},
		},
		{
			name:         "dedup existing tags with and without hash",
			content:      "hello\n#telegram #ai",
			existingTags: []string{"telegram", "#ai"},
			newTags:      []string{"#telegram", "#ai", "#reading"},
			wantContent:  "hello\n#telegram #ai #reading",
			wantAdded:    []string{"#reading"},
		},
		{
			name:         "all tags already present",
			content:      "hello\n#telegram #ai",
			existingTags: []string{"telegram", "ai"},
			newTags:      []string{"#telegram", "#ai"},
			wantContent:  "hello\n#telegram #ai",
			wantAdded:    nil,
		},
		{
			name:        "empty content",
			content:     "",
			newTags:     []string{"#inbox"},
			wantContent: "#inbox",
			wantAdded:   []string{"#inbox"},
		},
		{
			name:        "markdown heading is not a tag line",
			content:     "## Heading",
			newTags:     []string{"#notes"},
			wantContent: "## Heading\n #notes",
			wantAdded:   []string{"#notes"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gotContent, gotAdded := appendTags(tc.content, tc.existingTags, tc.newTags)
			if gotContent != tc.wantContent || !slices.Equal(gotAdded, tc.wantAdded) {
				t.Fatalf("got (%q, %v), want (%q, %v)", gotContent, gotAdded, tc.wantContent, tc.wantAdded)
			}
		})
	}
}

func TestFormatMemoTags(t *testing.T) {
	for _, tc := range []struct {
		name string
		tags []string
		want string
	}{
		{"empty", nil, ""},
		{"normalizes and deduplicates", []string{"telegram", " #ai ", "#telegram", "", "###", "work/go"}, "#telegram #ai #work/go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatMemoTags(tc.tags); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHandleReplyTag(t *testing.T) {
	botConfirmation := &models.Message{
		ID:   2,
		From: &models.User{ID: 99, IsBot: true},
		Text: "Content saved as PRIVATE with memos/test-memo",
	}

	t.Run("reply appends new tags via GET and PATCH", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var creates, patches atomic.Int32
		var gotMask string
		var gotBody memosapi.Memo
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"GET /api/memos/test-memo": respond(`{"name":"memos/test-memo","content":"hello\n#telegram","tags":["telegram"],"visibility":"PRIVATE"}`),
				"PATCH /api/memos/test-memo": func(w http.ResponseWriter, r *http.Request) {
					patches.Add(1)
					gotMask = r.URL.Query().Get("updateMask")
					if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `{"name":"memos/test-memo","tags":["telegram","reading","ai"],"visibility":"PRIVATE"}`)
				},
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					creates.Add(1)
					fmt.Fprint(w, `{"name":"memos/new-memo","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		msg := textMessage(1, "reading #ai")
		msg.ReplyToMessage = botConfirmation
		s.process(&models.Update{Message: msg})

		if creates.Load() != 0 {
			t.Fatalf("expected no POST /api/memos, got %d", creates.Load())
		}
		if patches.Load() != 1 {
			t.Fatalf("expected 1 PATCH, got %d", patches.Load())
		}
		if gotMask != "content" {
			t.Fatalf("updateMask = %q, want %q", gotMask, "content")
		}
		if want := "hello\n#telegram #reading #ai"; gotBody.Content != want {
			t.Fatalf("content = %q, want %q", gotBody.Content, want)
		}
		calls := tg.snapshot()
		if len(calls) != 2 {
			t.Fatalf("expected 2 telegram calls (reaction + edit), got %+v", calls)
		}
		if calls[0].method != "setMessageReaction" || calls[0].messageID != msg.ID || !strings.Contains(calls[0].reaction, "👍") {
			t.Fatalf("unexpected reaction call: %+v", calls[0])
		}
		if calls[1].method != "editMessageText" || calls[1].messageID != botConfirmation.ID || !strings.Contains(calls[1].text, `Tags: \#telegram \#reading \#ai`) {
			t.Fatalf("unexpected edit call: %+v", calls[1])
		}
		if len(calls[1].keyboard.InlineKeyboard) == 0 {
			t.Fatalf("expected confirmation keyboard to be preserved, got %+v", calls[1].keyboard)
		}
	})

	t.Run("reply with existing tags skips PATCH", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var patches atomic.Int32
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"GET /api/memos/test-memo": respond(`{"name":"memos/test-memo","content":"hello\n#telegram","tags":["telegram"],"visibility":"PRIVATE"}`),
				"PATCH /api/memos/test-memo": func(w http.ResponseWriter, _ *http.Request) {
					patches.Add(1)
					fmt.Fprint(w, `{"name":"memos/test-memo","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		msg := textMessage(1, "#telegram")
		msg.ReplyToMessage = botConfirmation
		s.process(&models.Update{Message: msg})

		if patches.Load() != 0 {
			t.Fatalf("expected no PATCH, got %d", patches.Load())
		}
		calls := tg.snapshot()
		if len(calls) != 2 {
			t.Fatalf("expected 2 telegram calls (reaction + edit), got %+v", calls)
		}
		if calls[0].method != "setMessageReaction" || calls[0].messageID != msg.ID || !strings.Contains(calls[0].reaction, "👌") {
			t.Fatalf("unexpected reaction call: %+v", calls[0])
		}
		if calls[1].method != "editMessageText" || calls[1].messageID != botConfirmation.ID || !strings.Contains(calls[1].text, `Tags: \#telegram`) {
			t.Fatalf("unexpected edit call: %+v", calls[1])
		}
	})

	t.Run("edit failure falls back to sendMessage", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		tg.failEdit = true
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"GET /api/memos/test-memo": respond(`{"name":"memos/test-memo","content":"hello\n#telegram","tags":["telegram"],"visibility":"PRIVATE"}`),
				"PATCH /api/memos/test-memo": func(w http.ResponseWriter, _ *http.Request) {
					fmt.Fprint(w, `{"name":"memos/test-memo","tags":["telegram","reading","ai"],"visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		msg := textMessage(1, "reading #ai")
		msg.ReplyToMessage = botConfirmation
		s.process(&models.Update{Message: msg})

		calls := tg.snapshot()
		if len(calls) != 3 {
			t.Fatalf("expected 3 telegram calls (reaction + failed edit + fallback send), got %+v", calls)
		}
		if calls[0].method != "setMessageReaction" || !strings.Contains(calls[0].reaction, "👍") {
			t.Fatalf("unexpected reaction call: %+v", calls[0])
		}
		if calls[1].method != "editMessageText" || calls[1].messageID != botConfirmation.ID {
			t.Fatalf("unexpected edit call: %+v", calls[1])
		}
		if calls[2].method != "sendMessage" || !strings.Contains(calls[2].text, `Tags added: \#reading \#ai`) {
			t.Fatalf("unexpected fallback call: %+v", calls[2])
		}
	})

	t.Run("forwarded reply creates new memo", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var creates atomic.Int32
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					creates.Add(1)
					fmt.Fprint(w, `{"name":"memos/new-memo","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		msg := textMessage(1, "forwarded content")
		msg.ReplyToMessage = botConfirmation
		msg.ForwardOrigin = &models.MessageOrigin{
			MessageOriginUser: &models.MessageOriginUser{
				SenderUser: models.User{FirstName: "Ada"},
			},
		}
		s.process(&models.Update{Message: msg})

		if creates.Load() != 1 {
			t.Fatalf("expected 1 POST /api/memos, got %d", creates.Load())
		}
	})

	t.Run("attachment reply creates new memo", func(t *testing.T) {
		tg := newFakeTelegram(t, map[string]fakeFile{
			"photo": {path: "photos/p.jpg", contentType: "image/jpeg", content: []byte("img")},
		})
		var creates, uploads atomic.Int32
		var gotAttachment memosapi.Attachment
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					creates.Add(1)
					fmt.Fprint(w, `{"name":"memos/new-memo","visibility":"PRIVATE"}`)
				},
				"POST /api/attachments": attachmentMemos(t, &uploads, false, &gotAttachment),
			}),
			Store: data,
		})
		msg := &models.Message{
			ID: 1, Chat: models.Chat{ID: 1}, From: &models.User{ID: 1},
			Caption:        "photo tag",
			Photo:          []models.PhotoSize{{FileID: "photo"}},
			ReplyToMessage: botConfirmation,
		}
		s.process(&models.Update{Message: msg})

		if creates.Load() != 1 {
			t.Fatalf("expected 1 POST /api/memos, got %d", creates.Load())
		}
		if uploads.Load() != 1 {
			t.Fatalf("expected 1 upload, got %d", uploads.Load())
		}
	})

	t.Run("reply to non-bot message creates new memo", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var creates atomic.Int32
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					creates.Add(1)
					fmt.Fprint(w, `{"name":"memos/new-memo","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		msg := textMessage(1, "reading")
		msg.ReplyToMessage = &models.Message{
			ID:   5,
			From: &models.User{ID: 1, IsBot: false},
			Text: "Content saved as PRIVATE with memos/test-memo",
		}
		s.process(&models.Update{Message: msg})

		if creates.Load() != 1 {
			t.Fatalf("expected 1 POST /api/memos, got %d", creates.Load())
		}
	})
}
