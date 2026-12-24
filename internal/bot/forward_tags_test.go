package bot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"

	"github.com/usememos/memogram/internal/memosapi"
)

func TestParsePureHashtags(t *testing.T) {
	for _, tc := range []struct {
		name   string
		text   string
		want   []string
		wantOK bool
	}{
		{"space separated", "#a #b", []string{"#a", "#b"}, true},
		{"chinese comma and hierarchical", "#a，#work/go, #a", []string{"#a", "#work/go"}, true},
		{"mixed plain word", "a #b", nil, false},
		{"plain text", "hello world", nil, false},
		{"hashes only", "###", nil, false},
		{"empty", "   ", nil, false},
		{"comma separated with empty hash", "#a, #", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parsePureHashtags(tc.text)
			if ok != tc.wantOK || !slices.Equal(got, tc.want) {
				t.Fatalf("parsePureHashtags(%q) = (%v, %v), want (%v, %v)", tc.text, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func forwardedTextMessage(userID int64, msgID int, text string) *models.Message {
	msg := textMessage(userID, text)
	msg.ID = msgID
	msg.ForwardOrigin = &models.MessageOrigin{
		MessageOriginUser: &models.MessageOriginUser{
			SenderUser: models.User{FirstName: "Ada"},
		},
	}
	return msg
}

func newShortWindowTagger() *forwardTagger {
	ft := newForwardTagger()
	ft.preWindow = 60 * time.Millisecond
	ft.postWindow = 250 * time.Millisecond
	return ft
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestForwardTags(t *testing.T) {
	t.Run("forward first then pure hashtag comment", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var creates, patches atomic.Int32
		var patchedContent string
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, r *http.Request) {
					creates.Add(1)
					fmt.Fprint(w, `{"name":"memos/f1","content":"Forwarded from Ada\nhi","visibility":"PRIVATE"}`)
				},
				"GET /api/memos/f1": respond(`{"name":"memos/f1","content":"Forwarded from Ada\nhi","visibility":"PRIVATE"}`),
				"PATCH /api/memos/f1": func(w http.ResponseWriter, r *http.Request) {
					patches.Add(1)
					var body memosapi.Memo
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					patchedContent = body.Content
					fmt.Fprint(w, `{"name":"memos/f1","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		s.forwardTags = newShortWindowTagger()

		s.process(&models.Update{Message: forwardedTextMessage(1, 10, "hi")})
		s.process(&models.Update{Message: textMessage(1, "#reading #ai")})

		if creates.Load() != 1 {
			t.Fatalf("creates = %d, want 1", creates.Load())
		}
		if patches.Load() != 1 {
			t.Fatalf("patches = %d, want 1", patches.Load())
		}
		if want := "Forwarded from Ada\nhi\n #reading #ai"; patchedContent != want {
			t.Fatalf("patched content = %q, want %q", patchedContent, want)
		}
		calls := tg.snapshot()
		if len(calls) != 2 || !strings.Contains(calls[1].text, `Tags added: \#reading \#ai`) {
			t.Fatalf("unexpected telegram calls: %+v", calls)
		}
	})

	t.Run("multi-forward first then pure hashtag comment", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var mu sync.Mutex
		var nextID atomic.Int32
		stored := map[string]string{}
		patched := map[string]string{}

		routes := map[string]http.HandlerFunc{
			"POST /api/memos": func(w http.ResponseWriter, r *http.Request) {
				var body memosapi.Memo
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				name := fmt.Sprintf("memos/m%d", nextID.Add(1))
				mu.Lock()
				stored[name] = body.Content
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(memosapi.Memo{Name: name, Content: body.Content, Visibility: memosapi.PRIVATE})
			},
		}
		for _, id := range []string{"m1", "m2", "m3"} {
			name := "memos/" + id
			routes["GET /api/"+name] = func(w http.ResponseWriter, _ *http.Request) {
				mu.Lock()
				content := stored[name]
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(memosapi.Memo{Name: name, Content: content, Visibility: memosapi.PRIVATE})
			}
			routes["PATCH /api/"+name] = func(w http.ResponseWriter, r *http.Request) {
				var body memosapi.Memo
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				mu.Lock()
				patched[name] = body.Content
				mu.Unlock()
				_ = json.NewEncoder(w).Encode(memosapi.Memo{Name: name, Content: body.Content, Visibility: memosapi.PRIVATE})
			}
		}

		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{Memos: fakeMemos(t, routes), Store: data})
		s.forwardTags = newShortWindowTagger()

		s.process(&models.Update{Message: forwardedTextMessage(1, 1, "one")})
		s.process(&models.Update{Message: forwardedTextMessage(1, 2, "two")})
		s.process(&models.Update{Message: forwardedTextMessage(1, 3, "three")})
		s.process(&models.Update{Message: textMessage(1, "#reading #ai")})

		mu.Lock()
		defer mu.Unlock()
		if len(patched) != 3 {
			t.Fatalf("patched %d memos (%v), want 3", len(patched), patched)
		}
		for name, content := range patched {
			if !strings.HasSuffix(content, "\n #reading #ai") {
				t.Fatalf("%s content = %q, want suffix %q", name, content, "\n #reading #ai")
			}
		}
		calls := tg.snapshot()
		if len(calls) != 4 || !strings.Contains(calls[3].text, `Tags added: \#reading \#ai`) {
			t.Fatalf("unexpected telegram calls: %+v", calls)
		}
	})

	t.Run("album forward deduplicated to single PATCH", func(t *testing.T) {
		tg := newFakeTelegram(t, map[string]fakeFile{
			"p1": {path: "photos/1.jpg", contentType: "image/jpeg", content: []byte("1")},
			"p2": {path: "photos/2.jpg", contentType: "image/jpeg", content: []byte("2")},
		})
		var creates, patches, uploads atomic.Int32
		var gotAttachment memosapi.Attachment
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					creates.Add(1)
					fmt.Fprint(w, `{"name":"memos/alb1","content":"Forwarded from Ada\nalbum","visibility":"PRIVATE"}`)
				},
				"POST /api/attachments": attachmentMemos(t, &uploads, false, &gotAttachment),
				"GET /api/memos/alb1":   respond(`{"name":"memos/alb1","content":"Forwarded from Ada\nalbum","visibility":"PRIVATE"}`),
				"PATCH /api/memos/alb1": func(w http.ResponseWriter, _ *http.Request) {
					patches.Add(1)
					fmt.Fprint(w, `{"name":"memos/alb1","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		s.forwardTags = newShortWindowTagger()

		origin := &models.MessageOrigin{MessageOriginUser: &models.MessageOriginUser{SenderUser: models.User{FirstName: "Ada"}}}
		s.process(&models.Update{Message: &models.Message{
			ID: 1, Chat: models.Chat{ID: 1}, From: &models.User{ID: 1},
			MediaGroupID: "g1", Caption: "album", Photo: []models.PhotoSize{{FileID: "p1"}}, ForwardOrigin: origin,
		}})
		s.process(&models.Update{Message: &models.Message{
			ID: 2, Chat: models.Chat{ID: 1}, From: &models.User{ID: 1},
			MediaGroupID: "g1", Photo: []models.PhotoSize{{FileID: "p2"}}, ForwardOrigin: origin,
		}})
		s.process(&models.Update{Message: textMessage(1, "#photos")})

		if creates.Load() != 1 {
			t.Fatalf("creates = %d, want 1", creates.Load())
		}
		if patches.Load() != 1 {
			t.Fatalf("patches = %d, want 1", patches.Load())
		}
	})

	t.Run("pure hashtag comment first then single forward", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var mu sync.Mutex
		var created []string
		var patches atomic.Int32
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, r *http.Request) {
					var body memosapi.Memo
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					mu.Lock()
					created = append(created, body.Content)
					mu.Unlock()
					fmt.Fprint(w, `{"name":"memos/pre1","visibility":"PRIVATE"}`)
				},
				"PATCH /api/memos/pre1": func(w http.ResponseWriter, _ *http.Request) {
					patches.Add(1)
					fmt.Fprint(w, `{"name":"memos/pre1","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		s.forwardTags = newShortWindowTagger()

		s.process(&models.Update{Message: textMessage(1, "#reading #ai")})
		s.process(&models.Update{Message: forwardedTextMessage(1, 10, "hi")})

		time.Sleep(100 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(created) != 1 {
			t.Fatalf("created %d memos (%v), want 1", len(created), created)
		}
		if want := "Forwarded from Ada\nhi\n #reading #ai"; created[0] != want {
			t.Fatalf("created content = %q, want %q", created[0], want)
		}
		if patches.Load() != 0 {
			t.Fatalf("patches = %d, want 0", patches.Load())
		}
	})

	t.Run("pure hashtag comment first then multi-forward", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var mu sync.Mutex
		var created []string
		var nextID atomic.Int32
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, r *http.Request) {
					var body memosapi.Memo
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					mu.Lock()
					created = append(created, body.Content)
					mu.Unlock()
					name := fmt.Sprintf("memos/pm%d", nextID.Add(1))
					_ = json.NewEncoder(w).Encode(memosapi.Memo{Name: name, Visibility: memosapi.PRIVATE})
				},
			}),
			Store: data,
		})
		s.forwardTags = newShortWindowTagger()

		s.process(&models.Update{Message: textMessage(1, "#reading #ai")})
		s.process(&models.Update{Message: forwardedTextMessage(1, 1, "one")})
		s.process(&models.Update{Message: forwardedTextMessage(1, 2, "two")})
		s.process(&models.Update{Message: forwardedTextMessage(1, 3, "three")})

		time.Sleep(100 * time.Millisecond)

		mu.Lock()
		defer mu.Unlock()
		if len(created) != 3 {
			t.Fatalf("created %d memos (%v), want 3", len(created), created)
		}
		for i, c := range created {
			if !strings.HasSuffix(c, "\n #reading #ai") {
				t.Fatalf("created[%d] = %q, want suffix %q", i, c, "\n #reading #ai")
			}
		}
	})

	t.Run("standalone pure hashtag creates memo after preWindow", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var mu sync.Mutex
		var created []string
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, r *http.Request) {
					var body memosapi.Memo
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					mu.Lock()
					created = append(created, body.Content)
					mu.Unlock()
					fmt.Fprint(w, `{"name":"memos/solo","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		s.forwardTags = newShortWindowTagger()

		s.process(&models.Update{Message: textMessage(1, "#standalone")})

		waitFor(t, 500*time.Millisecond, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(created) == 1
		})
		mu.Lock()
		defer mu.Unlock()
		if created[0] != "#standalone" {
			t.Fatalf("created[0] = %q, want %q", created[0], "#standalone")
		}
	})

	t.Run("normal text immediately after forward creates separate memo", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		var creates, patches atomic.Int32
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					n := creates.Add(1)
					fmt.Fprintf(w, `{"name":"memos/n%d","visibility":"PRIVATE"}`, n)
				},
				"PATCH /api/memos/n1": func(w http.ResponseWriter, _ *http.Request) {
					patches.Add(1)
					fmt.Fprint(w, `{"name":"memos/n1","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		s.forwardTags = newShortWindowTagger()

		s.process(&models.Update{Message: forwardedTextMessage(1, 1, "fwd")})
		s.process(&models.Update{Message: textMessage(1, "just a normal thought")})

		if creates.Load() != 2 {
			t.Fatalf("creates = %d, want 2", creates.Load())
		}
		if patches.Load() != 0 {
			t.Fatalf("patches = %d, want 0", patches.Load())
		}
	})

	t.Run("concurrent hashtag waits for in-flight forward POST", func(t *testing.T) {
		tg := newFakeTelegram(t, nil)
		postStarted := make(chan struct{})
		releasePost := make(chan struct{})
		var creates, patches atomic.Int32
		var patchedContent string
		data := openStore(t)
		bindUser(t, data, 1, "test-token")
		s := newTestService(t, tg, Options{
			Memos: fakeMemos(t, map[string]http.HandlerFunc{
				"POST /api/memos": func(w http.ResponseWriter, _ *http.Request) {
					creates.Add(1)
					close(postStarted)
					<-releasePost
					fmt.Fprint(w, `{"name":"memos/race1","content":"Forwarded from Ada\nhi","visibility":"PRIVATE"}`)
				},
				"GET /api/memos/race1": respond(`{"name":"memos/race1","content":"Forwarded from Ada\nhi","visibility":"PRIVATE"}`),
				"PATCH /api/memos/race1": func(w http.ResponseWriter, r *http.Request) {
					patches.Add(1)
					var body memosapi.Memo
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					patchedContent = body.Content
					fmt.Fprint(w, `{"name":"memos/race1","visibility":"PRIVATE"}`)
				},
			}),
			Store: data,
		})
		s.forwardTags = newShortWindowTagger()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			s.process(&models.Update{Message: forwardedTextMessage(1, 1, "hi")})
		}()
		<-postStarted
		go func() {
			defer wg.Done()
			s.process(&models.Update{Message: textMessage(1, "#sync")})
		}()

		time.Sleep(25 * time.Millisecond)
		close(releasePost)
		wg.Wait()

		if creates.Load() != 1 {
			t.Fatalf("creates = %d, want 1", creates.Load())
		}
		if patches.Load() != 1 {
			t.Fatalf("patches = %d, want 1", patches.Load())
		}
		if want := "Forwarded from Ada\nhi\n #sync"; patchedContent != want {
			t.Fatalf("patched content = %q, want %q", patchedContent, want)
		}
	})
}
