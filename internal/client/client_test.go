package client

import "testing"

func TestAPIEndpointRestrictsCleartextToLoopback(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"http://127.0.0.1:8444", true},
		{"http://[::1]:8444", true},
		{"https://controller.example.test", true},
		{"http://controller.example.test", false},
		{"http://100.100.100.10", false},
		{"https://name:secret@controller.example.test", false},
	} {
		if _, err := apiEndpoint(tc.url); (err == nil) != tc.want {
			t.Errorf("apiEndpoint(%q) error = %v, accepted = %t", tc.url, err, tc.want)
		}
	}
}
