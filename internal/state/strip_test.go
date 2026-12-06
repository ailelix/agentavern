package state

import "testing"

func TestStripJSONComments(t *testing.T) {
	for in, want := range map[string]string{
		`{"a": 1, // c` + "\n" + `"b": [1, 2,],}`: `{"a": 1, ` + "\n" + `"b": [1, 2]}`,
		`{/* x */"u": "http://x, y", 'k': ',}'}`:  `{"u": "http://x, y", 'k': ',}'}`,
		`{"a": "say \"hi\" // not a comment",}`:   `{"a": "say \"hi\" // not a comment"}`,
		`[1, /* c */ ]`:                           `[1  ]`,
	} {
		if got := StripJSONComments(in); got != want {
			t.Errorf("StripJSONComments(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}
