package bot

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/usememos/memogram/internal/memosapi"
)

const (
	// defaultPreTagWindow is how long a pure-#tag message waits for a
	// following forward (and how long a matched pre-tag stays active so all
	// messages in a multi-forward batch receive it).
	defaultPreTagWindow = 2 * time.Second
	// defaultPostTagWindow is how long a recent forward batch remains open
	// for a trailing pure-#tag comment.
	defaultPostTagWindow = 5 * time.Second
)

// parsePureHashtags parses text as a list of explicit hashtags. It returns
// (tags, true) only when text contains at least one token and every token
// starts with "#" followed by non-empty content. Tokens may be separated by
// whitespace or English/Chinese commas. Duplicates are removed preserving order.
func parsePureHashtags(text string) ([]string, bool) {
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == '，'
	})
	if len(tokens) == 0 {
		return nil, false
	}
	seen := make(map[string]struct{}, len(tokens))
	var tags []string
	for _, token := range tokens {
		if !strings.HasPrefix(token, "#") {
			return nil, false
		}
		tag := strings.TrimLeft(token, "#")
		if tag == "" {
			return nil, false
		}
		normalized := "#" + tag
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		tags = append(tags, normalized)
	}
	return tags, true
}

func mergeUniqueTags(base, extra []string) []string {
	seen := make(map[string]struct{}, len(base)+len(extra))
	var merged []string
	for _, list := range [][]string{base, extra} {
		for _, tag := range list {
			if _, ok := seen[tag]; ok {
				continue
			}
			seen[tag] = struct{}{}
			merged = append(merged, tag)
		}
	}
	return merged
}

type forwardSlot struct {
	done chan struct{}
	once sync.Once
	memo *memosapi.Memo
}

func (s *forwardSlot) finish(memo *memosapi.Memo) {
	s.once.Do(func() {
		s.memo = memo
		close(s.done)
	})
}

type forwardBatch struct {
	slots     []*forwardSlot
	updatedAt time.Time
}

type pendingPreTag struct {
	tags     []string
	expires  time.Time
	matched  bool
	timer    *time.Timer
	onExpire func()
}

// forwardTagger coordinates bidirectional short-window association between
// forwarded messages (including multi-message batches) and pure-#tag comments
// within the same chat.
type forwardTagger struct {
	preWindow  time.Duration
	postWindow time.Duration
	now        func() time.Time

	mu      sync.Mutex
	pre     map[int64]*pendingPreTag
	batches map[int64]*forwardBatch
}

func newForwardTagger() *forwardTagger {
	return &forwardTagger{
		preWindow:  defaultPreTagWindow,
		postWindow: defaultPostTagWindow,
		now:        time.Now,
		pre:        map[int64]*pendingPreTag{},
		batches:    map[int64]*forwardBatch{},
	}
}

// beginForward registers an incoming forwarded message in the chat's active
// forward batch and returns its completion slot along with any pending pre-tags
// from a preceding comment.
func (t *forwardTagger) beginForward(chatID int64) (*forwardSlot, []string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	var preTags []string
	if p := t.pre[chatID]; p != nil && !now.After(p.expires) {
		p.matched = true
		p.expires = now.Add(t.preWindow)
		p.timer.Reset(t.preWindow)
		preTags = slices.Clone(p.tags)
	}

	batch := t.batches[chatID]
	if batch == nil || now.Sub(batch.updatedAt) > t.postWindow {
		batch = &forwardBatch{}
		t.batches[chatID] = batch
	}
	slot := &forwardSlot{done: make(chan struct{})}
	batch.slots = append(batch.slots, slot)
	batch.updatedAt = now
	return slot, preTags
}

// waitRecentForwards waits for all forwards in the chat's recent batch to
// finish creating their memos and returns the deduplicated list. It returns
// (nil, false) when there is no recent batch or all forwards failed.
func (t *forwardTagger) waitRecentForwards(ctx context.Context, chatID int64) ([]*memosapi.Memo, bool) {
	t.mu.Lock()
	batch := t.batches[chatID]
	if batch == nil || t.now().Sub(batch.updatedAt) > t.postWindow {
		t.mu.Unlock()
		return nil, false
	}

	idx := 0
	for idx < len(batch.slots) {
		pending := slices.Clone(batch.slots[idx:])
		idx = len(batch.slots)
		t.mu.Unlock()

		for _, slot := range pending {
			select {
			case <-slot.done:
			case <-ctx.Done():
				return nil, false
			}
		}

		t.mu.Lock()
		if t.batches[chatID] != batch {
			break
		}
	}

	seen := make(map[string]struct{}, len(batch.slots))
	var memos []*memosapi.Memo
	for _, slot := range batch.slots {
		if slot.memo == nil {
			continue
		}
		if _, ok := seen[slot.memo.Name]; ok {
			continue
		}
		seen[slot.memo.Name] = struct{}{}
		memos = append(memos, slot.memo)
	}
	t.mu.Unlock()

	if len(memos) == 0 {
		return nil, false
	}
	return memos, true
}

// deferPreTag holds a pure-#tag message for preWindow waiting for a following
// forward. If no forward arrives before the window expires, fallback is called.
func (t *forwardTagger) deferPreTag(chatID int64, tags []string, fallback func()) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.now()
	merged := slices.Clone(tags)
	if old := t.pre[chatID]; old != nil {
		old.timer.Stop()
		if !old.matched && !now.After(old.expires) {
			merged = mergeUniqueTags(old.tags, tags)
		}
	}

	p := &pendingPreTag{
		tags:     merged,
		expires:  now.Add(t.preWindow),
		onExpire: fallback,
	}
	t.pre[chatID] = p
	p.timer = time.AfterFunc(t.preWindow, func() {
		t.mu.Lock()
		if t.pre[chatID] != p {
			t.mu.Unlock()
			return
		}
		if t.now().Before(p.expires) {
			t.mu.Unlock()
			return
		}
		delete(t.pre, chatID)
		matched := p.matched
		onExpire := p.onExpire
		t.mu.Unlock()
		if !matched && onExpire != nil {
			onExpire()
		}
	})
}
