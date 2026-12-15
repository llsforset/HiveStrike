package console

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// MinPasswordRunes is how short the password of the page may be. A page
// that is opened from another machine is asked for it on every request, and
// a short one is found by trying.
const MinPasswordRunes = 12

// SetPassword makes the page ask for the password on every read and every
// write. An empty password asks for nothing, as the page always did: it is
// then served on the loopback interface only. The password is kept in memory
// and is written to no log.
func (c *Console) SetPassword(secret []byte) {
	c.passwordMu.Lock()
	defer c.passwordMu.Unlock()
	c.password = string(secret)
}

// wrongPassword notes a request that did not carry the password.
func (c *Console) wrongPassword() {
	c.passwordMu.Lock()
	c.wrong++
	c.passwordMu.Unlock()
}

// WrongPasswords is how many requests came without the right password since
// the engine started.
func (c *Console) WrongPasswords() int {
	c.passwordMu.Lock()
	defer c.passwordMu.Unlock()
	return c.wrong
}

// askPassword answers the request with a refusal that says a password is
// wanted, and notes the attempt.
func (c *Console) askPassword(w http.ResponseWriter, r *http.Request) {
	c.wrongPassword()
	h := w.Header()
	h.Set("WWW-Authenticate", `Bearer realm="HiveStrike"`)
	http.Error(w, "the management page asks for its password (Authorization: Bearer)", http.StatusUnauthorized)
}

// authorized says whether the request carries the password. With none set it
// always does. The comparison takes the same time whatever matched.
func (c *Console) authorized(r *http.Request) bool {
	c.passwordMu.Lock()
	want := c.password
	c.passwordMu.Unlock()
	if want == "" {
		return true
	}
	// A password shorter than the one wanted, and no password at all, make
	// the comparison answer false: it is false whenever the lengths differ.
	return subtle.ConstantTimeCompare([]byte(bearerOf(r)), []byte(want)) == 1
}

// bearerOf is the word after "Bearer " in the Authorization header, or "".
func bearerOf(r *http.Request) string {
	h := r.Header.Get("Authorization")
	// "Bearer" is six letters; the seventh is the space that separates it
	// from the password.
	const scheme = "Bearer "
	if len(h) <= len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return ""
	}
	return strings.TrimSpace(h[len(scheme):])
}
