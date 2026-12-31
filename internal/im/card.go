package im

import "encoding/json"

// Card is provider-native rendered JSON. The bridge never inspects it.
type Card []byte

func (c Card) MarshalJSON() ([]byte, error) {
	if len(c) == 0 {
		return []byte("null"), nil
	}
	return []byte(c), nil
}

// FormPair is one label/value row on an approval card.
type FormPair struct {
	Label string
	Value string
}

// FormOption is one selectable answer.
type FormOption struct {
	Label      string
	AllowsText bool
}

// FormQuestion is one question on an approval card.
type FormQuestion struct {
	Prompt   string
	Multiple bool
	Options  []FormOption
}

// Form is the provider-neutral approval payload.
type Form struct {
	Title     string
	Context   []FormPair
	Questions []FormQuestion
}

// CardMeta identifies the interaction behind an approval card.
type CardMeta struct {
	InteractionID string
	AgentID       string
}

// ProfileChoice is one selectable agent profile.
type ProfileChoice struct {
	Name string
	ID   string
}

// DecodeCard is a convenience for providers that need the raw JSON.
func DecodeCard(card Card, out any) error { return json.Unmarshal(card, out) }
