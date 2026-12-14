package main

import "testing"

func TestPMPublicBaseURL(t *testing.T) {
	cases := []struct {
		name      string
		publicURL string
		appURL    string
		want      string
	}{
		{
			name:      "prefers publicURL over appURL and trims whitespace/slash",
			publicURL: " https://api.example.com/// ",
			appURL:    "https://app.example.com/",
			want:      "https://api.example.com",
		},
		{
			name:      "falls back to appURL when publicURL is empty",
			publicURL: "",
			appURL:    "https://app.example.com/",
			want:      "https://app.example.com",
		},
		{
			name:      "falls back to appURL when publicURL is whitespace only",
			publicURL: "   ",
			appURL:    "  http://10.101.102.116:3080/ ",
			want:      "http://10.101.102.116:3080",
		},
		{
			name:      "returns empty when both are empty",
			publicURL: "  ",
			appURL:    "",
			want:      "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pmPublicBaseURL(tc.publicURL, tc.appURL); got != tc.want {
				t.Fatalf("pmPublicBaseURL(%q, %q) = %q, want %q", tc.publicURL, tc.appURL, got, tc.want)
			}
		})
	}
}
