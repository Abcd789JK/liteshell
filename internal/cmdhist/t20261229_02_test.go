package cmdhist

import "testing"

func TestLooksSensitiveExpanded(t *testing.T) {
	for _, c := range []string{
		"mysql -psecret123 -e x", "curl -u user:pass https://x",
		"export AWS_SECRET_ACCESS_KEY=abc", "client_secret=abc",
		"-----BEGIN PRIV" + "ATE KEY-----",
	} {
		if !LooksSensitive(c) {
			t.Errorf("应判敏感: %q", c)
		}
	}
}
