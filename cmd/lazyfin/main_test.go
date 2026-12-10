package main

import "testing"

func TestResolveHealthcheckAddr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{":8787", "127.0.0.1:8787"},
		{"0.0.0.0:8787", "127.0.0.1:8787"},
		{"[::]:8787", "127.0.0.1:8787"},
		{"127.0.0.1:9000", "127.0.0.1:9000"},
		{"[::1]:8787", "[::1]:8787"},
	}
	for _, tc := range cases {
		if got := resolveHealthcheckAddr(tc.in); got != tc.want {
			t.Errorf("resolveHealthcheckAddr(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
