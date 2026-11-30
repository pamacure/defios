package config_test

import (
	"encoding/json"
	"testing"
	"time"

	"defios.com/internal/config"
)

// An Age crosses JSON whole, no age included, as an Attach carries it.
func TestAnAgeRoundTripsThroughJSON(t *testing.T) {
	for _, a := range []config.Age{0, config.Age(36 * time.Hour), config.Age(90 * 24 * time.Hour)} {
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		var got config.Age
		if err := json.Unmarshal(raw, &got); err != nil || got != a {
			t.Errorf("%s through JSON = %v, %v", raw, got, err)
		}
	}
	var got config.Age
	if err := json.Unmarshal([]byte(`"-1h"`), &got); err == nil {
		t.Error("a negative Age read from JSON")
	}
}
