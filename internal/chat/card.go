package chat

import (
	"context"
	"encoding/json"
	"fmt"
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

// BuildCard renders a form as an interactive card payload.
//
// Permission forms are rendered as two buttons (Allow/Deny). Question forms render one
// button per option. Free-text answers are not collected from the card yet.
func BuildCard(form Form) (string, error) {
	card := map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": form.Title},
			"template": "orange",
		},
	}
	elements := make([]map[string]any, 0, len(form.Context)+len(form.Questions)+1)
	for _, pair := range form.Context {
		elements = append(elements, map[string]any{
			"tag": "div",
			"text": map[string]any{
				"tag":     "lark_md",
				"content": fmt.Sprintf("**%s**\n%s", pair.Label, pair.Value),
			},
		})
	}
	for _, question := range form.Questions {
		elements = append(elements, map[string]any{
			"tag":  "div",
			"text": map[string]any{"tag": "lark_md", "content": question.Prompt},
		})
	}
	card["elements"] = elements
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
