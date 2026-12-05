package main

import "testing"

func TestBroadConfigACL(t *testing.T) {
	const user = "S-1-5-21-123-456-789-1001"
	for _, sample := range []struct {
		sddl  string
		broad bool
	}{
		{"D:P(A;;FA;;;" + user + ")(A;;FA;;;SY)", false},
		{"D:(A;ID;FR;;;BU)", true},
		{"D:(D;;FR;;;WD)(A;;FA;;;" + user + ")", false},
		{"D:NO_ACCESS_CONTROL", true},
	} {
		if got := broadConfigACL(sample.sddl, user); got != sample.broad {
			t.Errorf("%s: got %t, want %t", sample.sddl, got, sample.broad)
		}
	}
}
