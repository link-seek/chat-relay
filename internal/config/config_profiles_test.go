package config

import "testing"

func TestParseProfiles(t *testing.T) {
	profiles, err := parseProfiles("chat=aprf_1, research=aprf_2")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(profiles) != 2 || profiles[0].Name != "chat" || profiles[0].ID != "aprf_1" || profiles[1].Name != "research" || profiles[1].ID != "aprf_2" {
		t.Fatalf("profiles = %#v", profiles)
	}
	if _, err := parseProfiles("broken"); err == nil {
		t.Fatal("expected error for entry without =")
	}
	if _, err := parseProfiles("a=x,a=y"); err == nil {
		t.Fatal("expected error for duplicate name")
	}
	if got, err := parseProfiles("  "); err != nil || got != nil {
		t.Fatalf("empty input = %#v, %v", got, err)
	}
}
