package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
)

// Form is a renderable interaction: a title, labelled context rows and questions.
type Form struct {
	Title     string
	Context   []FormPair
	Questions []FormQuestion
}

// FormPair is one label/value row shown as evidence.
type FormPair struct {
	Label string
	Value string
}

// FormQuestion is one prompt with its selectable options.
type FormQuestion struct {
	Prompt   string
	Multiple bool
	Options  []FormOption
}

// FormOption is one selectable answer.
type FormOption struct {
	Label      string
	AllowsText bool
}

// CardAction is a decoded button click on an interactive card.
type CardAction struct {
	EventID       string
	OperatorID    string
	OpenMessageID string
	OpenChatID    string
	Value         map[string]string
}

// CardMeta carries the identifiers a button must send back.
type CardMeta struct {
	InteractionID string
	AgentID       string
}

// BuildCard renders a form as a card JSON 2.0 payload with callback buttons.
//
// Layout follows the official 2.0 structure: `schema`, `body.elements`, and buttons as
// `{"tag":"button","behaviors":[{"type":"callback","value":{...}}]}`. The deprecated
// 1.0 `action` container is not used.
func BuildCard(form Form, meta CardMeta) (string, error) {
	card := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": form.Title},
			"template": "orange",
		},
	}
	elements := make([]map[string]any, 0, len(form.Context)+len(form.Questions)*2+2)
	for _, pair := range form.Context {
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": fmt.Sprintf("**%s**：%s", pair.Label, pair.Value),
		})
	}
	for _, question := range form.Questions {
		elements = append(elements, map[string]any{"tag": "markdown", "content": question.Prompt})
		for index, option := range question.Options {
			buttonType := "default"
			if index == 0 {
				buttonType = "primary"
			} else if option.Label == "Deny" {
				buttonType = "danger"
			}
			elements = append(elements, map[string]any{
				"tag":  "button",
				"text": map[string]any{"tag": "plain_text", "content": option.Label},
				"type": buttonType,
				"behaviors": []map[string]any{{
					"type": "callback",
					"value": map[string]string{
						"interaction_id": meta.InteractionID,
						"agent_id":       meta.AgentID,
						"option":         strconv.Itoa(index),
					},
				}},
			})
		}
	}
	card["body"] = map[string]any{"elements": elements}
	encoded, err := json.Marshal(card)
	if err != nil {
		return "", fmt.Errorf("encode card: %w", err)
	}
	return string(encoded), nil
}

// rawCardAction mirrors the callback fields the relay needs.
type rawCardAction struct {
	Header struct {
		EventID   string `json:"event_id"`
		EventType string `json:"event_type"`
	} `json:"header"`
	Event struct {
		Operator struct {
			OpenID string `json:"open_id"`
		} `json:"operator"`
		Action struct {
			Value map[string]string `json:"value"`
		} `json:"action"`
		Context struct {
			OpenMessageID string `json:"open_message_id"`
			OpenChatID    string `json:"open_chat_id"`
		} `json:"context"`
	} `json:"event"`
}

// ParseCardAction decodes a card callback payload.
func ParseCardAction(payload []byte) (CardAction, error) {
	var raw rawCardAction
	if err := json.Unmarshal(payload, &raw); err != nil {
		return CardAction{}, fmt.Errorf("decode card action: %w", err)
	}
	if raw.Event.Action.Value == nil {
		return CardAction{}, fmt.Errorf("decode card action: missing action value")
	}
	if raw.Event.Operator.OpenID == "" {
		return CardAction{}, fmt.Errorf("decode card action: missing operator")
	}
	return CardAction{
		EventID:       raw.Header.EventID,
		OperatorID:    raw.Event.Operator.OpenID,
		OpenMessageID: raw.Event.Context.OpenMessageID,
		OpenChatID:    raw.Event.Context.OpenChatID,
		Value:         raw.Event.Action.Value,
	}, nil
}

// SendCard posts an interactive card and returns its message id.
func (a *API) SendCard(ctx context.Context, chatID, cardJSON, uuid string) (string, error) {
	return a.sendMessage(ctx, chatID, "interactive", cardJSON, uuid)
}

// ProfileChoice is one selectable launch profile shown on the selection card.
type ProfileChoice struct {
	Name string
	ID   string
}

// BuildProfileCard renders the profile selection card for a new conversation as card
// JSON 2.0 with one callback button per choice.
func BuildProfileCard(conversation string, choices []ProfileChoice) (string, error) {
	card := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": "选择 agent"},
			"template": "blue",
		},
	}
	elements := make([]map[string]any, 0, len(choices)+1)
	elements = append(elements, map[string]any{
		"tag":     "markdown",
		"content": "请选择这次会话使用的 agent profile（1 小时内有效）：",
	})
	for _, choice := range choices {
		elements = append(elements, map[string]any{
			"tag":  "button",
			"text": map[string]any{"tag": "plain_text", "content": choice.Name},
			"type": "default",
			"behaviors": []map[string]any{{
				"type": "callback",
				"value": map[string]string{
					"action":       "select_profile",
					"conversation": conversation,
					"profile_id":   choice.ID,
				},
			}},
		})
	}
	card["body"] = map[string]any{"elements": elements}
	encoded, err := json.Marshal(card)
	if err != nil {
		return "", fmt.Errorf("encode card: %w", err)
	}
	return string(encoded), nil
}
