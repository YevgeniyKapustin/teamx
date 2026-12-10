package redact

import (
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	for in, leak := range map[string]string{
		"token glpat-" + "abcdefghij1234567890":                                            "glpat-" + "abcdefghij",
		"gh" + "p_abcdefghijklmnopqrstuvwxyz0123":                                          "ghp_abcdefghij",
		"key sk-" + "ant-api03-abcdefghijklmnopqrst":                                       "abcdefghijklmnop",
		"AK" + "IAABCDEFGHIJKLMNOP":                                                        "AK" + "IAABCDEFGHIJKLMNOP",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz":                                 "abcdefghijklmnopqrstuvwxyz",
		"postgres://user:hunter22@db:5432/x":                                               "hunter22",
		"DB_PASSWORD=supersecret1":                                                         "supersecret1",
		"see /home/alice/.config/app/creds.json for details":                               "creds.json",
		"-----BEGIN RSA PRIVATE" + " KEY-----\nMIIabc\n-----END RSA PRIVATE" + " KEY-----": "MIIabc",
	} {
		if out := String(in); strings.Contains(out, leak) {
			t.Errorf("%q leaked %q: %q", in, leak, out)
		}
	}
	for in, leak := range map[string]string{
		`{"password": "hunter22xyz"}`:                                 "hunter22xyz",
		`{"api_key":"abcdef123456"}`:                                  "abcdef123456",
		`{\"db_password\": \"hunter22xyz\"}`:                          "hunter22xyz",
		"--password hunter22xyz -h db":                                "hunter22xyz",
		"deploy --db-pass 'hunter22xyz'":                              "hunter22xyz",
		"cli --api-key abcdef123456":                                  "abcdef123456",
		"mysql -uroot -phunter22xyz app":                              "hunter22xyz",
		"MYSQLDUMP -u root -p'hunter22xyz' app":                       "hunter22xyz",
		"registry " + "npm_" + "abcdefghijklmnopqrstuvwxyz0123456789": "abcdefghijklmnop",
		"HF " + "hf_" + "abcdefghijklmnopqrstuvwxyzABCDEFGH":          "abcdefghijklmnop",
		"stripe " + "sk_" + "live_" + "abcdefghijklmnopqrstuvwx":      "abcdefghijklmnop",
		"stripe " + "sk_" + "test_" + "abcdefghijklmnopqrstuvwx":      "abcdefghijklmnop",
		"stripe " + "rk_" + "live_" + "abcdefghijklmnopqrstuvwx":      "abcdefghijklmnop",
	} {
		if out := String(in); strings.Contains(out, leak) {
			t.Errorf("%q leaked %q: %q", in, leak, out)
		}
	}
	for _, s := range []string{
		"plain text with password policy discussion",
		"run go test -p 4 -count=1 ./...",
		"--password",
		"mysql -u root -p app",
		"psql -h db -p 5432 -U app",
		"docker run -p 8080:80 image",
		"curl --passive-ftp --pass-thru file",
		"a hf_ prefix and npm_ prefix alone",
		"the --password flag",
	} {
		if String(s) != s {
			t.Errorf("false positive: %q -> %q", s, String(s))
		}
	}
	got := Any(map[string]any{"a": []any{"gh" + "p_abcdefghijklmnopqrstuvwxyz0123", 1}}).(map[string]any)
	if strings.Contains(got["a"].([]any)[0].(string), "ghp_") {
		t.Error("Any did not scrub nested strings")
	}
}

// The literal prefilter must never change the result: compare with every rule applied.
func TestPrefilterMatchesFullScan(t *testing.T) {
	full := func(s string) string {
		for _, r := range rules {
			s = r.rx.ReplaceAllString(s, r.repl)
		}
		return s
	}
	parts := []string{"x", " ", "\n", "=", ": ", "\"", "TOKEN", "toKen", "paſſword", "Bearer ", "AUTH_",
		"abcdefghijklmnopqrstuvwxyz0123456789", "glpat-", "ghp_", "sk-ant-", "xoxb-", "AKIA", "AIza", "eyJ", ".",
		"://u:", "@", "/Users/a/.config/", "~/.config/", "-----BEGIN RSA PRIVATE" + " KEY-----", "ApiKey", "Secret",
		`"`, `\`, "'", "password", "--", "--db-pass ", "-p", " -p", "mysql ", "MariaDB ", "npm_", "hf_", "sk_live_",
		"rk_test_", "hunter22xyz"}
	seed := uint32(1)
	for range 60000 {
		var b strings.Builder
		for range 1 + seed%9 {
			seed = seed*1664525 + 1013904223
			b.WriteString(parts[(seed>>8)%uint32(len(parts))])
		}
		in := b.String()
		if got, want := String(in), full(in); got != want {
			t.Fatalf("%q: prefiltered %q, full %q", in, got, want)
		}
	}
}

func BenchmarkString(b *testing.B) {
	s := strings.Repeat("postgres index cursor session digest inbox question answer search vector migration ", 120)
	b.SetBytes(int64(len(s)))
	for b.Loop() {
		String(s)
	}
}
