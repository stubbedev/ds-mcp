package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdmission(t *testing.T) {
	t.Parallel()
	local := []string{}
	listed := []string{"https://app.example", "https://dev.example:8443"}
	const ok = "localhost:7100"
	for _, tc := range []struct {
		allowed []string
		host    string
		origins []string
		admits  bool
	}{
		{local, "localhost", nil, true},
		{local, "LocalHost:7100", nil, true},
		{local, "127.0.0.1:7100", nil, true},
		{local, "[::1]:7100", nil, true},
		{local, "[::1]", nil, true},
		{local, "", nil, false},
		{local, "evil.example", nil, false},
		{local, "localhost.evil.com", nil, false},
		{local, "127.0.0.1.evil.com:7100", nil, false},
		{local, "evil.com@localhost", nil, false},
		{local, "localhost@evil.com", nil, false},
		{local, "localhost:7100@evil.com", nil, false},
		{local, "localhost:x", nil, false},
		{local, "localhost/evil.com", nil, false},
		{local, "localhost,evil.com", nil, false},
		{local, "192.168.1.10:7100", nil, false},
		{local, "0.0.0.0:7100", nil, false},
		{local, "[::ffff:192.168.1.10]", nil, false},
		{local, ok, []string{"http://localhost:3000"}, true},
		{local, ok, []string{"https://127.0.0.1"}, true},
		{local, ok, []string{"http://[::1]:3000"}, true},
		{local, ok, []string{"null"}, false},
		{local, ok, []string{""}, false},
		{local, ok, []string{"https://evil.example"}, false},
		{local, ok, []string{"http://localhost.evil.com"}, false},
		{local, ok, []string{"http://127.0.0.1.evil.com"}, false},
		{local, ok, []string{"http://localhost@evil.com"}, false},
		{local, ok, []string{"http://evil.com@localhost"}, false},
		{local, ok, []string{"http://localhost/path"}, false},
		{local, ok, []string{"localhost"}, false},
		{local, ok, []string{"http://localhost", "http://localhost"}, false},
		{local, ok, []string{"http://localhost", "https://evil.example"}, false},
		{listed, ok, []string{"https://app.example"}, true},
		{listed, "app.example", []string{"https://app.example"}, true},
		{listed, "app.example:9000", nil, true},
		{listed, "dev.example:8443", []string{"https://dev.example:8443"}, true},
		{listed, "dev.example:8444", nil, false},
		{listed, ok, []string{"https://dev.example"}, false},
		{listed, ok, []string{"http://app.example"}, false},
		{listed, ok, []string{"https://app.example.evil.com"}, false},
		{listed, "app.example.evil.com", nil, false},
		{listed, "evil.example", nil, false},
		{[]string{"*"}, "evil.example", []string{"https://evil.example"}, true},
		{[]string{"https://app.example", "*"}, "evil.example", []string{"null"}, true},
	} {
		admission, err := newAdmission(tc.allowed)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		request.Host = tc.host
		request.Header["Origin"] = tc.origins
		if err := admission.refuse(request); (err == nil) != tc.admits {
			t.Errorf("allowed %q, host %q, origins %q: %v", tc.allowed, tc.host, tc.origins, err)
		}
	}
	for _, setting := range []string{"app.example", "https://app.example/", "https://", "null", "https://*.example/x"} {
		if _, err := newAdmission([]string{setting}); err == nil {
			t.Errorf("accepted the setting %q", setting)
		}
	}
}
