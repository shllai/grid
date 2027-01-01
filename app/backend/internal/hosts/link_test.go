package hosts

import "testing"

func TestParseLinkFailureCode(t *testing.T) {
	cases := []struct {
		raw     string
		want    LinkFailureCode
		wantErr bool
	}{
		{"", LinkFailureNone, false},
		{"peer_unreachable", LinkFailurePeerUnreachable, false},
		{"peer_forbidden", LinkFailurePeerForbidden, false},
		{"unknown", LinkFailureNone, true},
		{"PEER_UNREACHABLE", LinkFailureNone, true},
	}
	for _, tc := range cases {
		got, err := ParseLinkFailureCode(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseLinkFailureCode(%q) err = %v, wantErr %v", tc.raw, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseLinkFailureCode(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestFormatFallbackAddCommand(t *testing.T) {
	cases := []struct {
		selfURL string
		want    string
	}{
		{"https://grid-dev-ws-05.tail1234.ts.net", "grid hosts add https://grid-dev-ws-05.tail1234.ts.net"},
		{"  https://grid-b.tail1234.ts.net  ", "grid hosts add https://grid-b.tail1234.ts.net"},
		{"", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := FormatFallbackAddCommand(tc.selfURL); got != tc.want {
			t.Errorf("FormatFallbackAddCommand(%q) = %q, want %q", tc.selfURL, got, tc.want)
		}
	}
}
