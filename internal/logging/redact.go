package logging

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
)

// sensitiveHeaders lists HTTP header names whose values must be redacted in
// debug output. Comparison is case-insensitive (header names are canonicalized
// by net/http).
var sensitiveHeaders = map[string]bool{
	"Authorization": true,
	"Set-Cookie":    true,
	"Cookie":        true,
}

// RedactString truncates s to the first 15 characters followed by "..." when
// len(s) > 15. For strings of 15 characters or fewer it returns "[redacted]"
// so that very short secrets are never shown at all.
func RedactString(s string) string {
	if len(s) > 15 {
		return s[:15] + "..."
	}
	return "[redacted]"
}

// RedactSensitiveHeaders returns a sanitized copy of headers suitable for
// debug logging. Sensitive header values (Authorization, Set-Cookie, Cookie)
// are replaced with a truncated/redacted form via RedactString. All other
// header values pass through unchanged.
func RedactSensitiveHeaders(h http.Header) map[string]string {
	safe := make(map[string]string, len(h))
	for k := range h {
		if sensitiveHeaders[http.CanonicalHeaderKey(k)] {
			safe[k] = RedactString(h.Get(k))
		} else {
			safe[k] = h.Get(k)
		}
	}
	return safe
}

// credentialFields lists the JSON fields whose values are credentials, in lower case without separators, so
// client_secret and clientSecret are one entry. Page and correlation tokens are not credentials.
var credentialFields = map[string]bool{
	"accesstoken":         true,
	"apikey":              true,
	"authkey":             true,
	"clientassertion":     true,
	"clientsecret":        true,
	"credential":          true,
	"credentials":         true,
	"passcode":            true,
	"password":            true,
	"personalaccesstoken": true,
	"pin":                 true,
	"privatekey":          true,
	"refreshtoken":        true,
	"secret":              true,
	"token":               true,
}

var fieldSeparators = strings.NewReplacer("_", "", "-", "")

// JSONBody is a request body to log. Its text leaves out the value of every credential field at any depth,
// and the whole body when it is not JSON. zap.Stringer builds the text only when the entry is written.
type JSONBody []byte

func (b JSONBody) String() string {
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	var body any
	if err := decoder.Decode(&body); err != nil {
		return "[redacted]"
	}
	if !redactCredentials(body) {
		return string(b)
	}
	safe, err := json.Marshal(body)
	if err != nil {
		return "[redacted]"
	}
	return string(safe)
}

// redactCredentials replaces the credential values inside value and reports whether there were any.
func redactCredentials(value any) bool {
	found := false
	switch v := value.(type) {
	case map[string]any:
		for name, field := range v {
			if credentialFields[strings.ToLower(fieldSeparators.Replace(name))] && field != nil {
				v[name] = "[redacted]"
				found = true
			} else if redactCredentials(field) {
				found = true
			}
		}
	case []any:
		for _, item := range v {
			if redactCredentials(item) {
				found = true
			}
		}
	}
	return found
}
