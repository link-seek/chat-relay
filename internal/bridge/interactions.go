package bridge

import (
	"context"
	"errors"
	"fmt"
	"strconv"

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
		messageID, err := b.sender.SendCard(ctx, chatID, cardJSON, "card:"+item.ID)
		if err != nil {
			return fmt.Errorf("send card: %w", err)
		}
		if err := b.store.UpsertInteraction(ctx, storeInteraction(item, agentID, conversation, messageID)); err != nil {
			return err
		}
		b.log.Info("interaction card sent",
			"interaction_id", item.ID, "agent_id", agentID, "chat_message_id", messageID)
	}
	return nil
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

// HandleCardAction resolves an interaction when an allowed operator clicks a button.
func (b *Bridge) HandleCardAction(ctx context.Context, action chat.CardAction) error {
	if !b.isOperator(action.OperatorID) {
		b.log.Warn("card action refused", "operator", action.OperatorID, "event_id", action.EventID)
		return ErrNotOperator
	}

	if action.Value["action"] == "select_profile" {
		return b.selectProfile(ctx, action)
	}

	interactionID := action.Value["interaction_id"]
	agentID := action.Value["agent_id"]
	if interactionID == "" || agentID == "" {
		return fmt.Errorf("card action missing identifiers")
	}
	optionIndex, err := strconv.Atoi(action.Value["option"])
	if err != nil {
		return fmt.Errorf("card action option: %w", err)
	}

	answer := upstream.Answer{OptionIndices: []int{optionIndex}, Text: action.Value["text"]}
	_, err = b.agents.Resolve(ctx, agentID, interactionID, []upstream.Answer{answer},
		upstream.Actor{TenantID: b.tenantID, UserID: action.OperatorID})
	if err != nil {
		// First writer wins: another person (or the dashboard) already answered.
		if !upstream.IsStatus(err, 409) {
			return fmt.Errorf("resolve interaction: %w", err)
		}
		b.log.Info("interaction already resolved elsewhere", "interaction_id", interactionID)
	}

	if err := b.store.SetInteractionState(ctx, interactionID, "resolved"); err != nil {
		return err
	}
	b.log.Info("interaction resolved from chat",
		"interaction_id", interactionID, "agent_id", agentID, "operator", action.OperatorID)
	return nil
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
