package contracts_test

import (
	"encoding/json"
	"testing"

	"github.com/osugodbless/paysplit/internal/contracts"
)

func TestNullable(t *testing.T) {
	t.Parallel()
	type body struct {
		Target contracts.Nullable[int64] `json:"target"`
	}
	tests := []struct {
		in        string
		set, null bool
		value     int64
		err       bool
	}{
		{`{}`, false, false, 0, false},
		{`{"target":null}`, true, true, 0, false},
		{`{"target": 500000}`, true, false, 500000, false},
		{`{"target":"5"}`, true, false, 0, true},
	}
	for _, tt := range tests {
		var b body
		err := json.Unmarshal([]byte(tt.in), &b)
		if (err != nil) != tt.err || (err == nil && (b.Target.Set != tt.set || b.Target.Null != tt.null || b.Target.Value != tt.value)) {
			t.Errorf("%s: %+v, %v", tt.in, b.Target, err)
		}
	}
}
