package chat

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildCardUsesJSON2AndCallbackButtons(t *testing.T) {
	form := Form{
		Title:   "Permission requested for run_command",
		Context: []FormPair{{Label: "Command", Value: "hostname"}},
		Questions: []FormQuestion{{
			Prompt:  "Allow this tool call?",
			Options: []FormOption{{Label: "Allow"}, {Label: "Deny", AllowsText: true}},
		}},
	}
	payload, err := BuildCard(form, CardMeta{InteractionID: "int_1", AgentID: "agt_1"})
	if err != nil {
		t.Fatalf("build card: %v", err)
	}

	var card map[string]any
	if err := json.Unmarshal([]byte(payload), &card); err != nil {
		t.Fatalf("decode card: %v", err)
	}
	if card["schema"] != "2.0" {
		t.Fatalf("schema = %v, want 2.0", card["schema"])
	}
	body, ok := card["body"].(map[string]any)
	if !ok {
		t.Fatalf("body missing: %v", card)
	}
	elements, ok := body["elements"].([]any)
	if !ok || len(elements) == 0 {
		t.Fatalf("elements missing: %v", body)
	}

	buttons := 0
	for _, raw := range elements {
		element, ok := raw.(map[string]any)
		if !ok || element["tag"] != "button" {
			continue
		}
		buttons++
		behaviors, ok := element["behaviors"].([]any)
		if !ok || len(behaviors) != 1 {
			t.Fatalf("button behaviors = %#v", element["behaviors"])
		}
		behavior := behaviors[0].(map[string]any)
		if behavior["type"] != "callback" {
			t.Fatalf("behavior type = %v", behavior["type"])
		}
		value, ok := behavior["value"].(map[string]any)
		if !ok {
			t.Fatalf("behavior value = %#v", behavior["value"])
		}
		if value["interaction_id"] != "int_1" || value["agent_id"] != "agt_1" {
			t.Fatalf("value = %#v", value)
		}
		if value["option"] == "" {
			t.Fatalf("option missing: %#v", value)
		}
	}
	if buttons != 2 {
		t.Fatalf("buttons = %d, want 2 (Allow, Deny)", buttons)
	}
	if !strings.Contains(payload, "hostname") || !strings.Contains(payload, "Permission requested") {
		t.Fatalf("card lost context: %s", payload)
	}
}
