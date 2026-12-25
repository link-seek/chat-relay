package bridge

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/link-seek/chat-relay/internal/chat"
	"github.com/link-seek/chat-relay/internal/store"
	"github.com/link-seek/chat-relay/internal/upstream"
)

// ErrNotOperator is returned when someone outside the allowlist touches a card.
var ErrNotOperator = errors.New("bridge: caller is not allowed to answer interactions")

// ReconcileInteractions asks the agent platform what is still open and presents any
// card the relay has not shown yet. It is the source of truth: stream hints may be lost.
func (b *Bridge) ReconcileInteractions(ctx context.Context, agentID string) error {
	items, err := b.agents.OpenInteractions(ctx, agentID)
	if err != nil {
		return fmt.Errorf("list interactions: %w", err)
	}

	conversation, bound, err := b.store.ConversationFor(ctx, agentID)
	if err != nil {
		return fmt.Errorf("lookup conversation: %w", err)
	}
	if !bound {
		return fmt.Errorf("no conversation bound to agent %s", agentID)
	}
	chatID, ok := chat.ChatIDFromKey(conversation)
	if !ok {
		return fmt.Errorf("unparsable conversation key %q", conversation)
	}

	replyTo := b.threadReply(ctx, conversation)
	for _, item := range items {
		if _, known, err := b.store.Interaction(ctx, item.ID); err != nil {
			return err
		} else if known {
			continue
		}

		interactionAgent := item.AgentID
		if interactionAgent == "" {
			interactionAgent = agentID
		}
		cardJSON, err := chat.BuildCard(formFromInteraction(item), chat.CardMeta{InteractionID: item.ID, AgentID: interactionAgent})
		if err != nil {
			return fmt.Errorf("build card: %w", err)
		}
		messageID, err := b.sendCard(ctx, chatID, replyTo, cardJSON, "card:"+item.ID)
		if err != nil {
			return fmt.Errorf("send card: %w", err)
		}
		b.recordBotMessage(ctx, conversation, messageID)
		if err := b.store.UpsertInteraction(ctx, storeInteraction(item, agentID, conversation, messageID)); err != nil {
			return err
		}
		b.log.Info("interaction card sent",
			"interaction_id", item.ID, "agent_id", agentID, "chat_message_id", messageID)
	}

	if err := b.closeStaleCards(ctx, agentID); err != nil {
		b.log.Warn("close stale interaction cards failed", "agent_id", agentID, "error", err)
	}
	return nil
}

// closeStaleCards refreshes cached open cards whose upstream state is no longer open
// (resolved in the dashboard or canceled) so they become read-only and unusable.
func (b *Bridge) closeStaleCards(ctx context.Context, agentID string) error {
	cached, err := b.store.OpenInteractionsFor(ctx, agentID)
	if err != nil {
		return err
	}
	if len(cached) == 0 {
		return nil
	}
	items, err := b.agents.AllInteractions(ctx, agentID)
	if err != nil {
		return fmt.Errorf("list interactions: %w", err)
	}
	byID := make(map[string]upstream.Interaction, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	for _, rec := range cached {
		item, ok := byID[rec.ID]
		if !ok || item.State == "" || item.State == "open" {
			continue
		}
		status, template := stateStatus(item.State)
		title := item.Request.Title
		if title == "" {
			title = "交互状态"
		}
		cardJSON, err := chat.BuildStatusCard(title, status, formFromInteraction(item).Context, template)
		if err != nil {
			return fmt.Errorf("build status card: %w", err)
		}
		if err := b.sender.UpdateCard(ctx, rec.MessageID, cardJSON); err != nil {
			return fmt.Errorf("update card %s: %w", rec.MessageID, err)
		}
		if err := b.store.SetInteractionState(ctx, rec.ID, item.State); err != nil {
			return err
		}
		b.log.Info("interaction card closed",
			"interaction_id", rec.ID, "state", item.State, "chat_message_id", rec.MessageID)
	}
	return nil
}

func stateStatus(state string) (string, string) {
	switch state {
	case "resolved":
		return "已处理（只读）", "green"
	case "canceled", "cancelled":
		return "已取消（只读）", "grey"
	default:
		return state + "（只读）", "grey"
	}
}

// selectProfile launches the agent chosen on a profile selection card.
func (b *Bridge) selectProfile(ctx context.Context, action chat.CardAction) error {
	key := action.Value["conversation"]
	profileID := action.Value["profile_id"]
	if key == "" || profileID == "" {
		return fmt.Errorf("profile selection missing identifiers")
	}
	pending, ok, err := b.store.PendingLaunch(ctx, key)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("no pending profile selection for %s", key)
	}
	if b.now().Unix() > pending.ExpiresAt {
		_ = b.store.DeletePendingLaunch(ctx, key)
		return ErrSelectionExpired
	}
	valid := false
	for _, profile := range b.profiles {
		if profile.ID == profileID {
			valid = true
			break
		}
	}
	if !valid {
		return fmt.Errorf("unknown profile %s", profileID)
	}
	attachments, err := decodeAttachments(pending.Attachments)
	if err != nil {
		return err
	}
	files, err := b.loadAttachments(ctx, pending.MessageID, attachments)
	if err != nil {
		return err
	}
	agent, err := b.agents.Launch(ctx, upstream.LaunchRequest{
		ProfileID:      profileID,
		Name:           agentName(key),
		Text:           pending.Text,
		Files:          files,
		Actor:          upstream.Actor{TenantID: pending.ActorTenant, UserID: pending.ActorUser},
		IdempotencyKey: "launch:" + key + ":" + pending.EventID,
	})
	if err != nil {
		return fmt.Errorf("launch agent: %w", err)
	}
	if err := b.store.Bind(ctx, key, agent.ID, profileID); err != nil {
		return fmt.Errorf("bind conversation: %w", err)
	}
	if err := b.store.DeletePendingLaunch(ctx, key); err != nil {
		return err
	}
	b.log.Info("agent launched from profile card", "conversation", key, "agent_id", agent.ID, "profile_id", profileID)
	if b.onAgent != nil {
		b.onAgent(agent.ID)
	}
	return nil
}

// HandleCardAction resolves an interaction and discards the updated card payload.
func (b *Bridge) HandleCardAction(ctx context.Context, action chat.CardAction) error {
	_, err := b.HandleCardActionCard(ctx, action)
	return err
}

// HandleCardActionCard resolves an interaction when an allowed operator clicks a button
// and returns a read-only replacement card JSON (empty when there is no card to update).
func (b *Bridge) HandleCardActionCard(ctx context.Context, action chat.CardAction) (string, error) {
	if !b.isOperator(action.OperatorID) {
		b.log.Warn("card action refused", "operator", action.OperatorID, "event_id", action.EventID)
		return "", ErrNotOperator
	}

	if action.Value["action"] == "select_profile" {
		return "", b.selectProfile(ctx, action)
	}

	interactionID := action.Value["interaction_id"]
	agentID := action.Value["agent_id"]
	if interactionID == "" || agentID == "" {
		return "", fmt.Errorf("card action missing identifiers")
	}
	optionIndex, err := strconv.Atoi(action.Value["option"])
	if err != nil {
		return "", fmt.Errorf("card action option: %w", err)
	}

	text := actionText(action)
	answer := upstream.Answer{OptionIndices: []int{optionIndex}, Text: text}
	resolved, err := b.agents.Resolve(ctx, agentID, interactionID, []upstream.Answer{answer},
		upstream.Actor{TenantID: b.tenantID, UserID: action.OperatorID})
	if err != nil {
		// First writer wins: another person (or the dashboard) already answered.
		if !upstream.IsStatus(err, 409) {
			return "", fmt.Errorf("resolve interaction: %w", err)
		}
		b.log.Info("interaction already resolved elsewhere", "interaction_id", interactionID)
		cardJSON, state := b.readOnlyCardFor(ctx, agentID, interactionID, "已在别处处理（只读）")
		if err := b.store.SetInteractionState(ctx, interactionID, state); err != nil {
			b.log.Warn("record interaction state failed", "interaction_id", interactionID, "error", err)
		}
		return cardJSON, nil
	}

	if err := b.store.SetInteractionState(ctx, interactionID, "resolved"); err != nil {
		return "", err
	}
	status := "已处理"
	template := "green"
	switch optionIndex {
	case 0:
		status = "已允许"
	case 1:
		status = "已拒绝"
		template = "red"
	default:
		status = fmt.Sprintf("已选择选项 %d", optionIndex)
		template = "grey"
	}
	if text != "" {
		status += "；原因：" + text
	}
	title := "交互已处理"
	var context []chat.FormPair
	if resolved.Request.Title != "" {
		form := formFromInteraction(resolved)
		title = resolved.Request.Title
		context = form.Context
	}
	cardJSON, err := chat.BuildStatusCard(title, status, context, template)
	if err != nil {
		return "", err
	}
	b.log.Info("interaction resolved from chat",
		"interaction_id", interactionID, "agent_id", agentID, "operator", action.OperatorID)
	return cardJSON, nil
}

// actionText prefers an explicit value text and otherwise reads the form's optional
// reason input submitted with the clicked button.
func actionText(action chat.CardAction) string {
	if text := strings.TrimSpace(action.Value["text"]); text != "" {
		return text
	}
	if question, ok := action.Value["question"]; ok {
		if text := strings.TrimSpace(action.FormValue["reason_"+question]); text != "" {
			return text
		}
	}
	var keys []string
	for key := range action.FormValue {
		if strings.HasPrefix(key, "reason_") {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if text := strings.TrimSpace(action.FormValue[key]); text != "" {
			return text
		}
	}
	return ""
}

// readOnlyCardFor builds a read-only card from the interaction's latest upstream state.
func (b *Bridge) readOnlyCardFor(ctx context.Context, agentID, interactionID, fallbackStatus string) (string, string) {
	items, err := b.agents.AllInteractions(ctx, agentID)
	if err == nil {
		for _, item := range items {
			if item.ID != interactionID {
				continue
			}
			state := item.State
			if state == "" || state == "open" {
				state = "resolved"
			}
			status, template := stateStatus(state)
			title := item.Request.Title
			if title == "" {
				title = "交互状态"
			}
			cardJSON, err := chat.BuildStatusCard(title, status, formFromInteraction(item).Context, template)
			if err == nil {
				return cardJSON, state
			}
		}
	}
	cardJSON, _ := chat.BuildStatusCard("交互状态", fallbackStatus, nil, "grey")
	return cardJSON, "resolved"
}

func (b *Bridge) isOperator(userID string) bool {
	if userID == "" {
		return false
	}
	for _, allowed := range b.operators {
		if allowed == userID {
			return true
		}
	}
	return false
}

// formFromInteraction maps the upstream form onto the chat-level renderable form.
func formFromInteraction(item upstream.Interaction) chat.Form {
	form := chat.Form{Title: item.Request.Title}
	for _, pair := range item.Request.Context {
		form.Context = append(form.Context, chat.FormPair{Label: pair.Label, Value: pair.Value})
	}
	for _, question := range item.Request.Questions {
		out := chat.FormQuestion{Prompt: question.Prompt, Multiple: question.Multiple}
		for _, option := range question.Options {
			out.Options = append(out.Options, chat.FormOption{Label: option.Label, AllowsText: option.AllowsText})
		}
		form.Questions = append(form.Questions, out)
	}
	return form
}

// storeInteraction maps an upstream interaction onto the cached record.
func storeInteraction(item upstream.Interaction, agentID, conversation, messageID string) store.InteractionRecord {
	return store.InteractionRecord{
		ID:           item.ID,
		AgentID:      agentID,
		Conversation: conversation,
		MessageID:    messageID,
		Kind:         item.Kind,
		State:        item.State,
	}
}
