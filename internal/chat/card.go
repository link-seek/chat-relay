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
	// FormValue carries submitted form fields keyed by input name (for example reason_0).
	FormValue map[string]string
}

// CardMeta carries the identifiers a button must send back.
type CardMeta struct {
	InteractionID string
	AgentID       string
}

// BuildCard renders a form as a card JSON 2.0 payload with callback buttons. A
// question with an option that allows free text is wrapped in a form container so the
// optional note (for example a Deny reason) is submitted with the clicked button.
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
	elements := make([]map[string]any, 0, len(form.Context)+len(form.Questions)*3+2)
	for _, pair := range form.Context {
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": fmt.Sprintf("**%s**：%s", pair.Label, pair.Value),
		})
	}
	for qIndex, question := range form.Questions {
		elements = append(elements, map[string]any{"tag": "markdown", "content": question.Prompt})
		allowsText := false
		for _, option := range question.Options {
			if option.AllowsText {
				allowsText = true
				break
			}
		}
		if !allowsText {
			for index, option := range question.Options {
				elements = append(elements, optionButton(meta, option, index, qIndex, false))
			}
			continue
		}
		formElements := []map[string]any{{
			"tag":           "input",
			"name":          fmt.Sprintf("reason_%d", qIndex),
			"placeholder":   map[string]any{"tag": "plain_text", "content": "可选：填写说明或拒绝原因"},
			"default_value": "",
			"required":      false,
		}}
		for index, option := range question.Options {
			formElements = append(formElements, optionButton(meta, option, index, qIndex, true))
		}
		elements = append(elements, map[string]any{
			"tag":      "form",
			"name":     fmt.Sprintf("form_q%d", qIndex),
			"elements": formElements,
		})
	}
	card["body"] = map[string]any{"elements": elements}
	encoded, err := json.Marshal(card)
	if err != nil {
		return "", fmt.Errorf("encode card: %w", err)
	}
	return string(encoded), nil
}

// optionButton renders one option as a callback button. Buttons inside a form submit
// the form so the optional input value travels with the clicked option.
func optionButton(meta CardMeta, option FormOption, index, questionIndex int, inForm bool) map[string]any {
	buttonType := "default"
	if index == 0 {
		buttonType = "primary"
	} else if option.Label == "Deny" {
		buttonType = "danger"
	}
	button := map[string]any{
		"tag":  "button",
		"text": map[string]any{"tag": "plain_text", "content": option.Label},
		"type": buttonType,
		"behaviors": []map[string]any{{
			"type": "callback",
			"value": map[string]string{
				"interaction_id": meta.InteractionID,
				"agent_id":       meta.AgentID,
				"option":         strconv.Itoa(index),
				"question":       strconv.Itoa(questionIndex),
			},
		}},
	}
	if inForm {
		button["name"] = fmt.Sprintf("btn_q%d_o%d", questionIndex, index)
		button["form_action_type"] = "submit"
	}
	return button
}

// BuildStatusCard renders a read-only card showing the final state of an interaction.
// It has no buttons, so a resolved or canceled card cannot be clicked again.
func BuildStatusCard(title, status string, context []FormPair, template string) (string, error) {
	if title == "" {
		title = "交互状态"
	}
	if template == "" {
		template = "grey"
	}
	card := map[string]any{
		"schema": "2.0",
		"header": map[string]any{
			"title":    map[string]any{"tag": "plain_text", "content": title},
			"template": template,
		},
	}
	elements := make([]map[string]any, 0, len(context)+1)
	elements = append(elements, map[string]any{
		"tag":     "markdown",
		"content": fmt.Sprintf("**状态**：%s", status),
	})
	for _, pair := range context {
		elements = append(elements, map[string]any{
			"tag":     "markdown",
			"content": fmt.Sprintf("**%s**：%s", pair.Label, pair.Value),
		})
	}
	card["body"] = map[string]any{"elements": elements}
	encoded, err := json.Marshal(card)
	if err != nil {
		return "", fmt.Errorf("encode status card: %w", err)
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
			Value     map[string]string `json:"value"`
			FormValue map[string]any    `json:"form_value"`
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
	formValue := make(map[string]string, len(raw.Event.Action.FormValue))
	for key, value := range raw.Event.Action.FormValue {
		if text, ok := value.(string); ok {
			formValue[key] = text
		}
	}
	return CardAction{
		EventID:       raw.Header.EventID,
		OperatorID:    raw.Event.Operator.OpenID,
		OpenMessageID: raw.Event.Context.OpenMessageID,
		OpenChatID:    raw.Event.Context.OpenChatID,
		Value:         raw.Event.Action.Value,
		FormValue:     formValue,
	}, nil
}

// SendCard posts an interactive card and returns its message id.
func (a *API) SendCard(ctx context.Context, chatID, cardJSON, uuid string) (string, error) {
	return a.sendMessage(ctx, chatID, "interactive", cardJSON, uuid)
}

// SendCardThread replies with a card in the thread of replyTo.
func (a *API) SendCardThread(ctx context.Context, chatID, replyTo, cardJSON, uuid string) (string, error) {
	if replyTo == "" {
		return a.SendCard(ctx, chatID, cardJSON, uuid)
	}
	return a.replyMessage(ctx, replyTo, "interactive", cardJSON, uuid)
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
