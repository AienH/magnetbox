package api

import (
	"strings"
	"testing"
)

func TestRedactLogLineHidesCredentials(t *testing.T) {
	cases := []struct {
		in      string
		secrets []string
	}{
		{`{"time":"t","url":"http://alice:s3cret@xray:8118"}`, []string{"alice", "s3cret"}},
		{`{"password":"hunter2","msg":"updated"}`, []string{"hunter2"}},
		{`level=INFO msg="login" password=hunter2 token=abc123`, []string{"hunter2", "abc123"}},
		{`proxy socks5://alice:p%40ss@proxy.local:1080`, []string{"alice", "p%40ss"}},
		{`{"username":"admin","email":"me@example.com","session":"sid-1"}`, []string{"admin", "me@example.com", "sid-1"}},
		{`{"api_key":"k-123","access_token":"t-456","client_secret":"s-789"}`, []string{"k-123", "t-456", "s-789"}},
		{`Authorization: Bearer abcdef123456`, []string{"abcdef123456"}},
	}
	for _, c := range cases {
		got := redactLogLine(c.in)
		for _, secret := range c.secrets {
			if strings.Contains(got, secret) {
				t.Errorf("redactLogLine(%q) leaked %q: %s", c.in, secret, got)
			}
		}
	}
}

func TestRedactLogLineKeepsDiagnosticContent(t *testing.T) {
	in := `{"level":"WARN","msg":"proxy slow","proxyURL":"http://xray:8118","path":"/api/tasks","status":200,"remote":"10.0.1.6","durationMs":42,"requestId":"abc123"}`
	got := redactLogLine(in)
	for _, want := range []string{"proxy slow", "http://xray:8118", "/api/tasks", "10.0.1.6", "requestId", "durationMs"} {
		if !strings.Contains(got, want) {
			t.Errorf("redactLogLine removed diagnostic content %q: %s", want, got)
		}
	}
}

func TestRedactLogLinePreservesSeparator(t *testing.T) {
	got := redactLogLine(`level=INFO password: hunter2`)
	if !strings.Contains(got, "password: ***") {
		t.Fatalf("separator/style not preserved: %s", got)
	}
	if strings.Contains(got, "hunter2") {
		t.Fatalf("secret leaked: %s", got)
	}
}

func TestParseLogLineJSON(t *testing.T) {
	line := parseLogLine(`{"time":"2026-12-08T21:00:00+08:00","level":"WARN","msg":"proxy slow","latencyMs":42}`)
	if line.Level != "WARN" {
		t.Fatalf("level = %q, want WARN", line.Level)
	}
	if line.Time == "" {
		t.Fatal("time was not extracted")
	}
	if !strings.Contains(line.Message, "proxy slow") || !strings.Contains(line.Message, "latencyMs=42") {
		t.Fatalf("message = %q", line.Message)
	}
}

func TestParseLogLineText(t *testing.T) {
	line := parseLogLine(`level=ERROR msg="disk full"`)
	if line.Level != "ERROR" {
		t.Fatalf("level = %q, want ERROR", line.Level)
	}
}

func TestParseProbeTarget(t *testing.T) {
	target, err := parseProbeTarget("")
	if err != nil {
		t.Fatalf("default target: %v", err)
	}
	if target.Scheme != "https" || target.Port() != "443" {
		t.Fatalf("unexpected default target: %s", target)
	}
	if _, err := parseProbeTarget("ftp://example.com"); err == nil {
		t.Fatal("expected ftp target to be rejected")
	}
	if _, err := parseProbeTarget("https://user:pass@example.com/"); err == nil {
		t.Fatal("expected credentials in target to be rejected")
	}
}
