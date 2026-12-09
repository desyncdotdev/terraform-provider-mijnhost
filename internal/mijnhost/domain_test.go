package mijnhost

import (
	"encoding/json"
	"testing"
)

// The API sends alg and flags as numbers although the spec says strings;
// both must be read.
func TestFlexInt(t *testing.T) {
	for in, want := range map[string]flexInt{`257`: 257, `"257"`: 257, `" 13 "`: 13, `null`: 0, `true`: 1, `false`: 0, `""`: 0} {
		var n flexInt
		if err := json.Unmarshal([]byte(in), &n); err != nil || n != want {
			t.Errorf("%s: got %d, %v; want %d", in, n, err, want)
		}
	}
	var n flexInt
	if err := json.Unmarshal([]byte(`"abc"`), &n); err == nil {
		t.Error("abc should not be read as a number")
	}
}
