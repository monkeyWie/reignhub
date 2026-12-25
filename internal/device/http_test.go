package device

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServiceURLCleartextPolicy(t *testing.T) {
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"http://127.0.0.1:7443", true},
		{"http://localhost:7443", true},
		{"http://[::1]:7443", true},
		{"http://10.0.4.191:7443", true},
		{"http://172.16.0.1:7443", true},
		{"http://192.168.1.2:7443", true},
		{"http://172.32.0.1:7443", true},
		{"http://100.64.0.1:7443", true},
		{"http://169.254.1.1:7443", true},
		{"http://0.0.0.0:7443", true},
		{"http://example.com:7443", true},
		{"http://8.8.8.8:7443", true},
		{"https://example.com", true},
		{"https://user:pass@example.com", false},
		{"https://example.com/path", false},
		{"ftp://example.com", false},
		{"http://user:password@example.com", false},
		{"http://example.com/path", false},
	} {
		_, err := ServiceURL(tc.url)
		if (err == nil) != tc.ok {
			t.Errorf("URL=%s: err=%v, want accepted=%v", tc.url, err, tc.ok)
		}
	}
}

func TestHostNetworkRequiresServiceID(t *testing.T) {
	for _, tc := range []struct {
		name, service string
		ok            bool
	}{
		{"valid", "service", true},
		{"missing-service", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"serviceId": tc.service})
			}))
			defer server.Close()
			policy, err := HostNetwork(context.Background(), server.URL)
			if (err == nil) != tc.ok {
				t.Fatalf("accepted=%v error=%v", tc.ok, err)
			}
			if tc.ok && policy.ServiceID != "service" {
				t.Fatal("identity changed")
			}
		})
	}
}
