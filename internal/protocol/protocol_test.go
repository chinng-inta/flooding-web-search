package protocol

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompactDupAndVersion(t *testing.T) {
	b, e := json.Marshal(Message{Type: "dup", QueryID: "id"})
	if e != nil {
		t.Fatal(e)
	}
	for _, key := range []string{"role", "deadline", "filters", "stats"} {
		if strings.Contains(string(b), key) {
			t.Fatal(string(b))
		}
	}
	for _, v := range []string{"0.2", "1.0", "2.0", "3.1", "3"} {
		if Compatible(v) {
			t.Fatalf("unknown version accepted: %s", v)
		}
	}
	if !Compatible(Version) {
		t.Fatal("own version rejected")
	}
}
