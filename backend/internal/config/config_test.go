package config

import "testing"

func TestParseRate(t *testing.T) {
	cases := []struct {
		in   string
		want int64
	}{
		{"0", 0},
		{"1024", 1024},
		{"500KB/s", 500 << 10},
		{"10MiB/s", 10 << 20},
		{"1.5GiB/s", int64(1.5 * float64(1<<30))},
		{"100Mbps", 12_500_000},
		{"2 GB/s", 2 << 30},
	}
	for _, c := range cases {
		got, err := ParseRate(c.in)
		if err != nil {
			t.Fatalf("ParseRate(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("ParseRate(%q) = %d, want %d", c.in, got, c.want)
		}
	}
	for _, bad := range []string{"", "abc", "-5KB/s", "10 XB/s"} {
		if _, err := ParseRate(bad); err == nil {
			t.Errorf("ParseRate(%q) should fail", bad)
		}
	}
}

func TestLoadRejectsMissingPasswordWithoutOptIn(t *testing.T) {
	t.Setenv("MB_PASSWORD", "")
	t.Setenv("MB_ALLOW_NO_AUTH", "false")
	if _, err := Load(); err == nil {
		t.Fatal("expected error when no password and auth not disabled")
	}
}

func TestLoadRejectsWildcardCors(t *testing.T) {
	t.Setenv("MB_PASSWORD", "x")
	t.Setenv("MB_CORS_ORIGINS", "*")
	if _, err := Load(); err == nil {
		t.Fatal("expected wildcard CORS origin to be rejected")
	}
}
