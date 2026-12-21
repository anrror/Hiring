package modelgateway

import (
	"errors"
	"testing"
)

func TestExtractJSON(t *testing.T) {
	cases := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "plain object", in: `{"summary":"ok"}`, want: `{"summary":"ok"}`},
		{name: "fenced", in: "```json\n{\"summary\":\"ok\"}\n```", want: `{"summary":"ok"}`},
		{name: "prose around", in: `Here is the draft: {"items":[]} done.`, want: `{"items":[]}`},
		{name: "nested", in: `{"a":{"b":[1,2]}}`, want: `{"a":{"b":[1,2]}}`},
		{name: "not JSON", in: `no object here`, wantErr: true},
		{name: "malformed", in: `{"a":}`, wantErr: true},
		{name: "empty", in: ``, wantErr: true},
	}
	for _, tc := range cases {
		got, err := ExtractJSON(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%s: expected error, got %q", tc.name, got)
			}
			if err != nil && !errors.Is(err, ErrBadResponse) {
				t.Errorf("%s: error = %v, want ErrBadResponse", tc.name, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
