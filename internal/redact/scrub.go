package redact

import (
	"regexp"
	"strings"
)

// secretName is a field's or header's name that says its value is a secret.
// A name that ends in pass (a db_pass) is one too; a name that only ends in
// key is not — a sort key, a cache key, a public key hold no secret.
var secretName = regexp.MustCompile(`(?i)` + secretNames.pattern() + `|authori[sz]ation|cookie|^key$|^pass$|_pass$`)

// SecretName says a field or header called name holds a secret: a token,
// key, password or cookie — not a count of tokens (max_tokens).
func SecretName(name string) bool {
	n := strings.ToLower(name)
	return secretName.MatchString(n) && !strings.HasSuffix(n, "tokens") && !strings.HasSuffix(n, "token_count")
}
