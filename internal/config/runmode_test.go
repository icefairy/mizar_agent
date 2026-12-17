package config

import (
	"encoding/json"
	"testing"
)

func TestRunModeJSONRoundTrip(t *testing.T) {
	in := `{"model":"m","run_mode":"gateway","web":{"username":"admin"}}`
	var c Config
	if err := json.Unmarshal([]byte(in), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if c.RunMode != "gateway" {
		t.Fatalf("RunMode = %q, want gateway", c.RunMode)
	}
	if c.Web == nil || c.Web.Username != "admin" {
		t.Fatalf("Web field lost: %+v", c.Web)
	}
	out, err := json.Marshal(&c)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back Config
	_ = json.Unmarshal(out, &back)
	if back.RunMode != "gateway" {
		t.Fatalf("round-trip RunMode = %q", back.RunMode)
	}
}

func TestRunModeOmitted(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"model":"m"}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.RunMode != "" {
		t.Fatalf("default RunMode = %q, want empty (platform default applies)", c.RunMode)
	}
	b, _ := json.Marshal(&c)
	if string(b) != `{"model":"m"}` && len(b) > 0 {
		// 只要 run_mode 不出现即可（其它字段omitempty行为不影响本断言）
		if contains(string(b), "run_mode") {
			t.Fatalf("empty RunMode must be omitted: %s", b)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
