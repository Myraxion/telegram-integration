package bot

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/usememos/memogram/internal/memos"
	"github.com/usememos/memogram/internal/memosapi"
)

var memoNamePattern = regexp.MustCompile(`\bmemos/[^\s\])]+`)

// replyTargetMemo returns the memo resource name referenced by the bot message
// that msg replies to, if any.
func replyTargetMemo(msg *models.Message) (string, bool) {
	if msg.ReplyToMessage == nil || msg.ReplyToMessage.From == nil || !msg.ReplyToMessage.From.IsBot {
		return "", false
	}
	name := memoNamePattern.FindString(msg.ReplyToMessage.Text)
	if name == "" {
		return "", false
	}
	if _, err := memos.MemoUID(name); err != nil {
		return "", false
	}
	return name, true
}

// parseReplyTags splits text on whitespace and English/Chinese commas,
// normalizes each token to start with "#", and deduplicates preserving order.
func parseReplyTags(text string) []string {
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == '，'
	})
	seen := make(map[string]struct{}, len(tokens))
	var tags []string
	for _, token := range tokens {
		tag := strings.TrimLeft(token, "#")
		if tag == "" {
			continue
		}
		normalized := "#" + tag
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		tags = append(tags, normalized)
	}
	return tags
}

// appendTags appends newTags not already in existingTags to content. If the
// last line of content consists solely of hashtags, the new tags are appended
// on the same line separated by spaces; otherwise they are placed on a new line
// with a leading space before the first hashtag so Markdown sync tools that
// collapse newlines still parse it as a tag. It returns the updated content and
// the tags that were actually added.
func appendTags(content string, existingTags, newTags []string) (string, []string) {
	existing := make(map[string]struct{}, len(existingTags))
	for _, t := range existingTags {
		tag := strings.TrimLeft(strings.TrimSpace(t), "#")
		if tag != "" {
			existing["#"+tag] = struct{}{}
		}
	}
	var added []string
	for _, t := range newTags {
		if _, ok := existing[t]; ok {
			continue
		}
		added = append(added, t)
	}
	if len(added) == 0 {
		return content, nil
	}
	tagLine := strings.Join(added, " ")
	if content == "" {
		return tagLine, added
	}
	if lastLineIsTags(content) {
		return content + " " + tagLine, added
	}
	return content + "\n " + tagLine, added
}

func lastLineIsTags(content string) bool {
	lines := strings.Split(content, "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		if !strings.HasPrefix(f, "#") {
			return false
		}
	}
	return true
}

func normalizeTags(tags []string) []string {
	seen := make(map[string]struct{}, len(tags))
	var out []string
	for _, t := range tags {
		tag := strings.TrimLeft(strings.TrimSpace(t), "#")
		if tag == "" {
			continue
		}
		normalized := "#" + tag
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out
}

func formatMemoTags(tags []string) string {
	return strings.Join(normalizeTags(tags), " ")
}

func (s *Service) editConfirmationWithTags(ctx context.Context, msg *models.Message, memo *memosapi.Memo, displayTags []string, link string) bool {
	if msg.ReplyToMessage == nil || msg.ReplyToMessage.ID == 0 {
		return false
	}
	var spaceTitle string
	if msg.From != nil {
		if defaultSpace := s.store.DefaultSpace(msg.From.ID); memo.Space != "" && memo.Space == defaultSpace.Name {
			spaceTitle = defaultSpace.Title
		}
	}
	text := fmt.Sprintf("Memo updated as %s with %s", memoStatus(memo, spaceTitle), link)
	if memo.Pinned {
		text += " 📌"
	}
	if tagLine := formatMemoTags(displayTags); tagLine != "" {
		text += "\nTags: " + bot.EscapeMarkdown(tagLine)
	}
	_, err := s.bot.EditMessageText(ctx, &bot.EditMessageTextParams{
		ChatID:      msg.Chat.ID,
		MessageID:   msg.ReplyToMessage.ID,
		Text:        text,
		ParseMode:   models.ParseModeMarkdown,
		ReplyMarkup: s.memoKeyboard(memo),
	})
	if err == nil || strings.Contains(err.Error(), "message is not modified") {
		return true
	}
	slog.Warn("failed to edit confirmation message with tags", slog.Any("err", redactTelegramError(err)))
	return false
}

// handleReplyTag appends the tags from msg.Text to the target memo.
func (s *Service) handleReplyTag(ctx context.Context, client *memos.Client, msg *models.Message, memoName string) {
	tags := parseReplyTags(msg.Text)
	if len(tags) == 0 {
		s.reply(ctx, msg.Chat.ID, "Please input at least one tag")
		return
	}
	memo, err := client.GetMemo(ctx, memoName)
	if err != nil {
		slog.Error("failed to get memo for tagging", slog.String("memo", memoName), slog.Any("err", err))
		s.reply(ctx, msg.Chat.ID, fmt.Sprintf("Memo %s not found", memoName))
		return
	}
	updated, added := appendTags(memo.Content, memo.Tags, tags)
	link, err := s.memoLink(memo)
	if err != nil {
		link = bot.EscapeMarkdown(memo.Name)
	}
	if len(added) == 0 {
		displayTags := memo.Tags
		if len(displayTags) == 0 {
			displayTags = tags
		}
		s.react(ctx, msg.Chat.ID, msg.ID, "👌")
		if !s.editConfirmationWithTags(ctx, msg, memo, displayTags, link) {
			s.send(ctx, &bot.SendMessageParams{
				ChatID:              msg.Chat.ID,
				Text:                fmt.Sprintf("Tags already present on %s", link),
				ParseMode:           models.ParseModeMarkdown,
				DisableNotification: true,
				ReplyParameters:     &models.ReplyParameters{MessageID: msg.ID},
			})
		}
		return
	}
	memo.Content = updated
	saved, err := client.UpdateMemo(ctx, memo, memos.FieldContent)
	if err != nil {
		slog.Error("failed to update memo tags", slog.String("memo", memoName), slog.Any("err", err))
		s.reply(ctx, msg.Chat.ID, "Failed to update memo")
		return
	}
	target := saved
	if target == nil {
		target = memo
	}
	displayTags := target.Tags
	if len(displayTags) == 0 {
		displayTags = mergeUniqueTags(normalizeTags(memo.Tags), added)
	}
	s.react(ctx, msg.Chat.ID, msg.ID, "👍")
	if !s.editConfirmationWithTags(ctx, msg, target, displayTags, link) {
		s.send(ctx, &bot.SendMessageParams{
			ChatID:              msg.Chat.ID,
			Text:                fmt.Sprintf("Tags added: %s to %s", bot.EscapeMarkdown(strings.Join(added, " ")), link),
			ParseMode:           models.ParseModeMarkdown,
			DisableNotification: true,
			ReplyParameters:     &models.ReplyParameters{MessageID: msg.ID},
		})
	}
}

// applyTagsToMemos appends tags to each target memo and sends a single silent
// summary reply.
func (s *Service) applyTagsToMemos(ctx context.Context, client *memos.Client, msg *models.Message, targets []*memosapi.Memo, tags []string) {
	var updatedLinks, alreadyLinks, addedTags []string
	seenAdded := make(map[string]struct{}, len(tags))
	failed := 0

	for _, target := range targets {
		memo, err := client.GetMemo(ctx, target.Name)
		if err != nil {
			slog.Error("failed to get memo for tagging", slog.String("memo", target.Name), slog.Any("err", err))
			failed++
			continue
		}
		updated, added := appendTags(memo.Content, memo.Tags, tags)
		link, err := s.memoLink(memo)
		if err != nil {
			link = bot.EscapeMarkdown(memo.Name)
		}
		if len(added) == 0 {
			alreadyLinks = append(alreadyLinks, link)
			continue
		}
		memo.Content = updated
		if _, err := client.UpdateMemo(ctx, memo, memos.FieldContent); err != nil {
			slog.Error("failed to update memo tags", slog.String("memo", target.Name), slog.Any("err", err))
			failed++
			continue
		}
		updatedLinks = append(updatedLinks, link)
		for _, tag := range added {
			if _, ok := seenAdded[tag]; !ok {
				seenAdded[tag] = struct{}{}
				addedTags = append(addedTags, tag)
			}
		}
	}

	var text string
	switch {
	case len(updatedLinks) > 0:
		text = fmt.Sprintf("Tags added: %s to %s", bot.EscapeMarkdown(strings.Join(addedTags, " ")), strings.Join(updatedLinks, ", "))
	case len(alreadyLinks) > 0 && failed == 0:
		text = fmt.Sprintf("Tags already present on %s", strings.Join(alreadyLinks, ", "))
	default:
		s.reply(ctx, msg.Chat.ID, "Failed to update memo")
		return
	}
	s.send(ctx, &bot.SendMessageParams{
		ChatID:              msg.Chat.ID,
		Text:                text,
		ParseMode:           models.ParseModeMarkdown,
		DisableNotification: true,
		ReplyParameters:     &models.ReplyParameters{MessageID: msg.ID},
	})
}
