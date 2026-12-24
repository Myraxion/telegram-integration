package bot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/go-telegram/bot/models"

	"github.com/usememos/memogram/internal/memosapi"
)

func TestFormatContent_MixedEntities(t *testing.T) {
	content := "See example.com and bold text link"
	entities := []models.MessageEntity{
		{
			Type:   models.MessageEntityTypeURL,
			Offset: 4,
			Length: 11,
		},
		{
			Type:   models.MessageEntityTypeBold,
			Offset: 20,
			Length: 4,
		},
		{
			Type:   models.MessageEntityTypeTextLink,
			Offset: 30,
			Length: 4,
			URL:    "https://example.com",
		},
	}

	got := formatContent(content, entities)
	want := "See [example.com](example.com) and **bold** text [link](https://example.com)"
	if got != want {
		t.Fatalf("unexpected content:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestFormatContent_OutOfOrderEntities(t *testing.T) {
	content := "Italic and bold"
	entities := []models.MessageEntity{
		{
			Type:   models.MessageEntityTypeBold,
			Offset: 11,
			Length: 4,
		},
		{
			Type:   models.MessageEntityTypeItalic,
			Offset: 0,
			Length: 6,
		},
	}

	got := formatContent(content, entities)
	want := "*Italic* and **bold**"
	if got != want {
		t.Fatalf("unexpected content:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestFormatContent_OverlappingEntities(t *testing.T) {
	content := "Overlap test"
	entities := []models.MessageEntity{
		{
			Type:   models.MessageEntityTypeBold,
			Offset: 0,
			Length: 7,
		},
		{
			Type:   models.MessageEntityTypeItalic,
			Offset: 5,
			Length: 4,
		},
	}

	got := formatContent(content, entities)
	want := "**Overlap** test"
	if got != want {
		t.Fatalf("unexpected content:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestFormatContentMultilineEntities(t *testing.T) {
	content := "first line\n\n  second line \nplain"
	entities := []models.MessageEntity{{Type: models.MessageEntityTypeBold, Offset: 0, Length: 26}}
	got := formatContent(content, entities)
	want := "**first line**\n\n  **second line** \nplain"
	if got != want {
		t.Fatalf("unexpected content:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestFormatContentCountsUTF16(t *testing.T) {
	// The emoji is two UTF-16 code units, so "bold" starts at offset 3.
	got := formatContent("🌱 bold", []models.MessageEntity{{Type: models.MessageEntityTypeBold, Offset: 3, Length: 4}})
	if want := "🌱 **bold**"; got != want {
		t.Fatalf("want %q, got %q", want, got)
	}
}

func TestFormatContentDoesNotReorderCallerEntities(t *testing.T) {
	entities := []models.MessageEntity{
		{Type: models.MessageEntityTypeBold, Offset: 4, Length: 1},
		{Type: models.MessageEntityTypeItalic, Offset: 0, Length: 1},
	}
	formatContent("a b c", entities)
	if entities[0].Offset != 4 {
		t.Fatal("formatContent sorted the caller's entities")
	}
}

func TestMessageContent(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  models.Message
		want string
	}{
		{"text", models.Message{Text: "hello"}, "hello"},
		{"caption wins", models.Message{Text: "ignored", Caption: "caption"}, "caption"},
		{"caption entities", models.Message{Caption: "a bold", CaptionEntities: []models.MessageEntity{{Type: models.MessageEntityTypeBold, Offset: 2, Length: 4}}}, "a **bold**"},
		{"forwarded user", models.Message{Text: "hi", ForwardOrigin: &models.MessageOrigin{MessageOriginUser: &models.MessageOriginUser{SenderUser: models.User{FirstName: "Ada", LastName: "Lovelace", Username: "ada"}}}}, "Forwarded from [Ada Lovelace](https://t.me/ada)\nhi"},
		{"forwarded user without last name", models.Message{Text: "hi", ForwardOrigin: &models.MessageOrigin{MessageOriginUser: &models.MessageOriginUser{SenderUser: models.User{FirstName: "Ada"}}}}, "Forwarded from Ada\nhi"},
		{"forwarded hidden user", models.Message{Text: "hi", ForwardOrigin: &models.MessageOrigin{MessageOriginHiddenUser: &models.MessageOriginHiddenUser{}}}, "Forwarded from Hidden User\nhi"},
		{"forwarded channel", models.Message{Text: "hi", ForwardOrigin: &models.MessageOrigin{MessageOriginChannel: &models.MessageOriginChannel{Chat: models.Chat{Title: "News", Username: "news"}}}}, "Forwarded from [News](https://t.me/news)\nhi"},
		{"forwarded chat", models.Message{Text: "hi", ForwardOrigin: &models.MessageOrigin{MessageOriginChat: &models.MessageOriginChat{SenderChat: models.Chat{Title: "Group"}}}}, "Forwarded from Group\nhi"},
		{"forwarded unknown origin", models.Message{Text: "hi", ForwardOrigin: &models.MessageOrigin{}}, "Forwarded from an unknown sender\nhi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := messageContent(&tc.msg); got != tc.want {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

func TestFormatMessageContent(t *testing.T) {
	origin := &models.MessageOrigin{
		MessageOriginUser: &models.MessageOriginUser{
			SenderUser: models.User{FirstName: "Ada", LastName: "Lovelace", Username: "ada"},
		},
	}
	header := "Forwarded from [Ada Lovelace](https://t.me/ada)"

	for _, tc := range []struct {
		name       string
		msg        models.Message
		forwardPos string
		want       string
	}{
		{"empty position defaults to top", models.Message{Text: "hi", ForwardOrigin: origin}, "", header + "\nhi"},
		{"top", models.Message{Text: "hi", ForwardOrigin: origin}, "top", header + "\nhi"},
		{"bottom", models.Message{Text: "hi", ForwardOrigin: origin}, "bottom", "hi\n" + header},
		{"none", models.Message{Text: "hi", ForwardOrigin: origin}, "none", "hi"},
		{"forwarded empty text top", models.Message{ForwardOrigin: origin}, "top", header},
		{"forwarded empty text bottom", models.Message{ForwardOrigin: origin}, "bottom", header},
		{"forwarded empty text none", models.Message{ForwardOrigin: origin}, "none", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := formatMessageContent(&tc.msg, tc.forwardPos); got != tc.want {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

func TestAppendDefaultTags(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		tags    []string
		want    string
	}{
		{"no tags", "hello", nil, "hello"},
		{"empty content with tags", "", []string{"#telegram", "#inbox"}, "#telegram #inbox"},
		{"content with tags", "hello", []string{"#telegram", "#inbox"}, "hello\n #telegram #inbox"},
		{"does not deduplicate", "hello #telegram", []string{"#telegram", "#inbox"}, "hello #telegram\n #telegram #inbox"},
		{"combined with forwarded bottom", formatMessageContent(&models.Message{
			Text: "hi",
			ForwardOrigin: &models.MessageOrigin{
				MessageOriginUser: &models.MessageOriginUser{
					SenderUser: models.User{FirstName: "Ada", Username: "ada"},
				},
			},
		}, "bottom"), []string{"#telegram", "#inbox"}, "hi\nForwarded from [Ada](https://t.me/ada)\n #telegram #inbox"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := appendDefaultTags(tc.content, tc.tags); got != tc.want {
				t.Fatalf("want %q, got %q", tc.want, got)
			}
		})
	}
}

func TestHandlerForwardOriginAndDefaultTags(t *testing.T) {
	t.Run("empty message rejected even with default tags", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var creates atomic.Int32
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					creates.Add(1)
					fmt.Fprint(w, `{"name":"memos/test-memo","visibility":"PRIVATE"}`)
				},
			}),
			Store:       data,
			DefaultTags: []string{"#telegram", "#inbox"},
		})
		s.process(&models.Update{Message: &models.Message{
			ID: 1, Chat: models.Chat{ID: 1}, From: &models.User{ID: 1},
		}})
		if creates.Load() != 0 {
			t.Fatalf("expected no memo to be created, got %d", creates.Load())
		}
		calls := tg.snapshot()
		if len(calls) != 1 || calls[0].text != "Please input memo content" {
			t.Fatalf("unexpected telegram calls: %+v", calls)
		}
	})

	t.Run("pure attachment gets default tags", func(t *testing.T) {
		tg := newFakeTelegram(t, map[string]fakeFile{
			"photo": {path: "photos/p.jpg", contentType: "image/jpeg", content: []byte("img")},
		})
		var gotMemo memosapi.Memo
		var uploads atomic.Int32
		var gotAttachment memosapi.Attachment
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, r *http.Request) {
					if err := json.NewDecoder(r.Body).Decode(&gotMemo); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `{"name":"memos/test-memo","visibility":"PRIVATE"}`)
				},
				"POST /api/attachments": attachmentMemos(t, &uploads, false, &gotAttachment),
			}),
			Store:       data,
			DefaultTags: []string{"#telegram", "#inbox"},
		})
		s.process(&models.Update{Message: &models.Message{
			ID: 1, Chat: models.Chat{ID: 1}, From: &models.User{ID: 1},
			Photo: []models.PhotoSize{{FileID: "photo"}},
		}})
		if want := "#telegram #inbox"; gotMemo.Content != want {
			t.Fatalf("memo content = %q, want %q", gotMemo.Content, want)
		}
		if uploads.Load() != 1 {
			t.Fatalf("expected 1 upload, got %d", uploads.Load())
		}
	})

	t.Run("forwarded text with bottom origin and default tags", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var gotMemo memosapi.Memo
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, r *http.Request) {
					if err := json.NewDecoder(r.Body).Decode(&gotMemo); err != nil {
						t.Error(err)
					}
					fmt.Fprint(w, `{"name":"memos/test-memo","visibility":"PRIVATE"}`)
				},
			}),
			Store:                 data,
			ForwardOriginPosition: "bottom",
			DefaultTags:           []string{"#telegram", "#inbox"},
		})
		msg := textMessage(1, "hello")
		msg.ForwardOrigin = &models.MessageOrigin{
			MessageOriginChannel: &models.MessageOriginChannel{
				Chat: models.Chat{Title: "News", Username: "news"},
			},
		}
		s.process(&models.Update{Message: msg})
		want := "hello\nForwarded from [News](https://t.me/news)\n #telegram #inbox"
		if gotMemo.Content != want {
			t.Fatalf("memo content = %q, want %q", gotMemo.Content, want)
		}
	})
}
