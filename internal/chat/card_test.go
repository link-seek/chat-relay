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

	var buttons []map[string]any
	collectTag(card, "button", &buttons)
	if len(buttons) != 2 {
		t.Fatalf("buttons = %d, want 2 (Allow, Deny)", len(buttons))
	}
	for _, element := range buttons {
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
	_ = elements
	if !strings.Contains(payload, "hostname") || !strings.Contains(payload, "Permission requested") {
		t.Fatalf("card lost context: %s", payload)
	}
}

func collectTag(value any, tag string, out *[]map[string]any) {
	switch node := value.(type) {
	case map[string]any:
		if node["tag"] == tag {
			*out = append(*out, node)
		}
		for _, child := range node {
			collectTag(child, tag, out)
		}
	case []any:
		for _, child := range node {
			collectTag(child, tag, out)
		}
	}
}

func TestBuildCardWrapsFreeTextOptionsInForm(t *testing.T) {
	form := Form{
		Title: "Permission requested for run_command",
		Questions: []FormQuestion{{
			Prompt:  "Allow this tool call?",
			Options: []FormOption{{Label: "Allow"}, {Label: "Deny", AllowsText: true}},
		}},
	}
	payload, err := BuildCard(form, CardMeta{InteractionID: "int_1", AgentID: "agt_1"})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var card map[string]any
	if err := json.Unmarshal([]byte(payload), &card); err != nil {
		t.Fatal(err)
	}
	var forms, inputs, buttons []map[string]any
	collectTag(card, "form", &forms)
	collectTag(card, "input", &inputs)
	collectTag(card, "button", &buttons)
	if len(forms) != 1 || forms[0]["name"] != "form_q0" {
		t.Fatalf("forms = %#v", forms)
	}
	if len(inputs) != 1 || inputs[0]["name"] != "reason_0" {
		t.Fatalf("inputs = %#v", inputs)
	}
	if len(buttons) != 2 {
		t.Fatalf("buttons = %#v", buttons)
	}
	for _, button := range buttons {
		if button["form_action_type"] != "submit" || button["name"] == "" {
			t.Fatalf("form button missing submit binding: %#v", button)
		}
	}
}

func TestParseCardActionReadsFormValue(t *testing.T) {
	payload := []byte(`{
		"schema":"2.0",
		"header":{"event_id":"evt-card"},
		"event":{
			"operator":{"open_id":"ou_operator"},
			"action":{
				"value":{"interaction_id":"int_1","agent_id":"agt_1","option":"1","question":"0"},
				"form_value":{"reason_0":"not on the build box","ignored":7}
			},
			"context":{"open_message_id":"om-card","open_chat_id":"oc-1"}
		}
	}`)
	action, err := ParseCardAction(payload)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if action.OperatorID != "ou_operator" || action.Value["option"] != "1" {
		t.Fatalf("action = %#v", action)
	}
	if action.FormValue["reason_0"] != "not on the build box" {
		t.Fatalf("form value = %#v", action.FormValue)
	}
	if _, exists := action.FormValue["ignored"]; exists {
		t.Fatalf("non-string form value kept: %#v", action.FormValue)
	}
}

func TestBuildStatusCardHasNoButtons(t *testing.T) {
	payload, err := BuildStatusCard("Permission requested", "已拒绝；原因：危险", []FormPair{{Label: "Command", Value: "rm -rf build"}}, "red")
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	var card map[string]any
	if err := json.Unmarshal([]byte(payload), &card); err != nil {
		t.Fatal(err)
	}
	var buttons []map[string]any
	collectTag(card, "button", &buttons)
	if len(buttons) != 0 {
		t.Fatalf("status card has buttons: %#v", buttons)
	}
	if card["schema"] != "2.0" || !strings.Contains(payload, "已拒绝") || !strings.Contains(payload, "rm -rf build") {
		t.Fatalf("status card content = %s", payload)
	}
}
