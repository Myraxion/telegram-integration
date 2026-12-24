package bot

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/usememos/memogram/internal/memos"
	"github.com/usememos/memogram/internal/memosapi"
	"github.com/usememos/memogram/internal/store"
)

// handleMessage routes replies to bot confirmations to tag updates, matches
// pure-#tag comments with recent or upcoming forwards in a short bidirectional
// window, and otherwise saves the message as a new memo.
func (s *Service) handleMessage(ctx context.Context, _ *bot.Bot, update *models.Update) {
	msg := update.Message
	if msg == nil || msg.From == nil {
		return
	}
	accessToken, ok := s.store.AccessToken(msg.From.ID)
	if !ok {
		s.reply(ctx, msg.Chat.ID, startFirst)
		return
	}
	_, hasFile := messageFile(msg)
	if msg.ForwardOrigin == nil && !hasFile {
		if memoName, ok := replyTargetMemo(msg); ok {
			s.handleReplyTag(ctx, s.memos.WithAccessToken(accessToken), msg, memoName)
			return
		}
		if tags, ok := parsePureHashtags(msg.Text); ok {
			if targets, matched := s.forwardTags.waitRecentForwards(ctx, msg.Chat.ID); matched {
				s.applyTagsToMemos(ctx, s.memos.WithAccessToken(accessToken), msg, targets, tags)
				return
			}
			s.forwardTags.deferPreTag(msg.Chat.ID, tags, func() {
				s.saveMessageAsMemo(context.WithoutCancel(ctx), accessToken, msg, nil)
			})
			return
		}
	}
	if msg.ForwardOrigin != nil {
		slot, preTags := s.forwardTags.beginForward(msg.Chat.ID)
		memo := s.saveMessageAsMemo(ctx, accessToken, msg, preTags)
		slot.finish(memo)
		return
	}
	s.saveMessageAsMemo(ctx, accessToken, msg, nil)
}

func (s *Service) saveMessageAsMemo(ctx context.Context, accessToken string, msg *models.Message, extraTags []string) *memosapi.Memo {
	file, hasFile := messageFile(msg)
	content := formatMessageContent(msg, s.forwardOriginPosition)
	if content == "" && !hasFile {
		s.reply(ctx, msg.Chat.ID, "Please input memo content")
		return nil
	}
	content = appendDefaultTags(content, s.defaultTags)
	if len(extraTags) > 0 {
		content, _ = appendTags(content, s.defaultTags, extraTags)
	}

	client := s.memos.WithAccessToken(accessToken)
	memo, lostSpace, err := s.createMemo(ctx, client, msg, content)
	if err != nil {
		slog.Error("failed to create memo", slog.Any("err", err))
		s.reply(ctx, msg.Chat.ID, "Failed to create memo")
		return nil
	}
	attachmentFailed := false
	if hasFile {
		if err := s.saveAttachment(ctx, client, file, memo); err != nil {
			attachmentFailed = true
			slog.Error("attachment upload failed", slog.Any("err", err))
		}
	}

	link, err := s.memoLink(memo)
	if err != nil {
		slog.Error("failed to link memo", slog.Any("err", err))
		s.reply(ctx, msg.Chat.ID, "Failed to save memo")
		return memo
	}
	var title string
	if defaultSpace := s.store.DefaultSpace(msg.From.ID); memo.Space != "" && memo.Space == defaultSpace.Name {
		title = defaultSpace.Title
	}
	text := fmt.Sprintf("Content saved as %s with %s", memoStatus(memo, title), link)
	if attachmentFailed {
		text = "Memo saved, but the attachment failed to upload. " + link
	}
	if lostSpace.Name != "" {
		text += fmt.Sprintf("\nYour default space %s is no longer available, so this memo was saved without it. Use /space to choose another.", escapeMarkdown(storedTitle(lostSpace)))
	}
	s.send(ctx, &bot.SendMessageParams{
		ChatID:              msg.Chat.ID,
		Text:                text,
		ParseMode:           models.ParseModeMarkdown,
		DisableNotification: true,
		ReplyParameters:     &models.ReplyParameters{MessageID: msg.ID},
		ReplyMarkup:         s.memoKeyboard(memo),
	})
	return memo
}

// createMemo creates the memo for a message. All parts of an album share the
// memo created for the first part to arrive, which carries the album caption.
// It also returns the sender's default space if the server rejected it, which
// only the part that created the memo reports.
func (s *Service) createMemo(ctx context.Context, client *memos.Client, msg *models.Message, content string) (*memosapi.Memo, store.Space, error) {
	var lostSpace store.Space
	// albums.memo calls create on this goroutine, if at all.
	create := func() (memo *memosapi.Memo, err error) {
		memo, lostSpace, err = s.createInDefaultSpace(ctx, client, msg.From.ID, content)
		return memo, err
	}
	if msg.MediaGroupID == "" {
		memo, err := create()
		return memo, lostSpace, err
	}
	memo, err := s.albums.memo(ctx, fmt.Sprintf("%d:%s", msg.Chat.ID, msg.MediaGroupID), create)
	return memo, lostSpace, err
}
