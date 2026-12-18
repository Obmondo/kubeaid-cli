// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package failure

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"os/user"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/Obmondo/clusteraid/pkg/config"
)

const redacted = "[redacted]"

// Environment values shorter than this aren't replaced: they'd match ordinary words. Everything in
// secrets.yaml, and every value given to AddSecret, is a secret, so it's replaced whatever its length.
const minSecretLength = 6

// base64Run matches a run of standard or URL-safe base64 long enough to hide a secret, like a
// Kubernetes Secret's data, a Docker config's "auth" or a whole values file.
var base64Run = regexp.MustCompile(`[A-Za-z0-9+/_-]{16,}={0,2}`)

var addedSecrets struct {
	sync.Mutex
	values []string
}

// AddSecret makes failure reports leave out value. Secrets from secrets.yaml, the SSH private key
// and the environment are left out already; use this for one that comes from elsewhere, like a
// flag.
func AddSecret(value string) {
	addedSecrets.Lock()
	defer addedSecrets.Unlock()
	addedSecrets.values = append(addedSecrets.values, value)
}

// secretNamePattern matches the names of config fields that hold secrets.
var secretNamePattern = regexp.MustCompile(`(?i)pass|secret|token|privatekey|private_key|apikey|api_key|encryptionkey|credential`)

// secretEnvPattern matches the names of environment variables that hold secrets. It's broader
// than secretNamePattern: a variable named like SSH_KEY or *_KEY_ID is worth leaving out.
var secretEnvPattern = regexp.MustCompile(`(?i)pass|secret|token|key|credential`)

// pathEnvPattern matches environment variables that only name where a secret is, like
// SSH_KEY_PATH. Their values are paths, and leaving them out would only garble the report.
var pathEnvPattern = regexp.MustCompile(`(?i)_(?:path|file|dir)$`)

// secretPatterns catch secrets whose value clusteraid doesn't know, like a key in a Helm error.
var secretPatterns = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{ // A private key, PEM or PGP armoured. The END line may be missing when the text was cut.
		regexp.MustCompile(`(?s)(-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----).*?(?:-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|\z)`),
		"${1}" + redacted,
	},
	{ // A PEM block in base64, like tls.key or client-key-data in a Kubernetes Secret or kubeconfig.
		// Anything starting with "-----BEGIN" encodes to this prefix.
		regexp.MustCompile(`LS0tLS1CRUdJTi[A-Za-z0-9+/=]{20,}`),
		redacted,
	},
	{ // A GitHub or GitLab token.
		regexp.MustCompile(`\b(?:gh[pousr]_|github_pat_|glpat-)[A-Za-z0-9_-]{10,}`),
		redacted,
	},
	{ // A JSON Web Token, like a Kubernetes service account token.
		regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}`),
		redacted,
	},
	{ // A secret given as a flag, like --token or --password, with its value after a space or =.
		regexp.MustCompile(`(?i)(--(?:token|auth-token|password|secret|api-key)[=\s]+)[^\s"']+`),
		"${1}" + redacted,
	},
	{ // An AWS access key ID.
		regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		redacted,
	},
	{ // An Authorization header value.
		regexp.MustCompile(`(?i)(\b(?:bearer|basic)\s+|authorization:\s*token\s+)[A-Za-z0-9._~+/=-]{8,}`),
		"${1}" + redacted,
	},
	{ // A secret-named key and its value, like password=..., "password": "...", clientSecret: ...,
		// access_token=... in a URL, or a Docker config's "auth": "...".
		regexp.MustCompile(`(?i)((?:password|passwd|secret|token|api[_-]?key|access[_-]?key|accountkey|auth)"?\s*[=:]\s*)(?:"[^"]*"|'[^']*'|[^\s,;&"']+)`),
		"${1}" + redacted,
	},
	{ // Credentials in a URL: a user and password, or a token, before the @ of the host.
		regexp.MustCompile(`(://)[^/\s@]+@`),
		"${1}" + redacted + "@",
	},
}

// redact removes every secret clusteraid knows of, and anything that looks like one, from text.
// It also replaces the home directory with ~, which leaves the username out.
func redact(text string, secrets []string) string {
	// A secret inside a bigger base64 value isn't found by exact match, so a run that decodes to
	// text holding one is left out whole.
	text = base64Run.ReplaceAllStringFunc(text, func(run string) string {
		if decoded, ok := decodeBase64Text(run); ok && redactSecrets(decoded, secrets) != decoded {
			return redacted
		}
		return run
	})
	text = redactSecrets(text, secrets)
	for _, home := range homeDirectories() {
		text = strings.ReplaceAll(text, home, "~")
	}
	return text
}

// redactSecrets replaces the known secrets and anything that looks like one.
func redactSecrets(text string, secrets []string) string {
	for _, secret := range secrets {
		text = strings.ReplaceAll(text, secret, redacted)
	}
	for _, rule := range secretPatterns {
		text = rule.pattern.ReplaceAllString(text, rule.replacement)
	}
	return text
}

// decodeBase64Text decodes run as standard or URL-safe base64, padded or not. ok is false unless it
// decodes to readable text: a long word or ID that happens to be valid base64 decodes to bytes that
// aren't.
func decodeBase64Text(run string) (string, bool) {
	for _, encoding := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	} {
		decoded, err := encoding.DecodeString(run)
		if err != nil {
			continue
		}
		text := string(decoded)
		readable := utf8.ValidString(text) && !strings.ContainsFunc(text, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
		})
		return text, readable
	}
	return "", false
}

// homeDirectories are the home directories whose paths name the user: this user's, and under
// sudo, the home of the user who ran sudo.
func homeDirectories() []string {
	var homes []string
	if home, err := os.UserHomeDir(); err == nil && len(home) > 1 {
		homes = append(homes, home)
	}
	if sudoUser := os.Getenv("SUDO_USER"); sudoUser != "" {
		if account, err := user.Lookup(sudoUser); err == nil && len(account.HomeDir) > 1 {
			homes = append(homes, account.HomeDir)
		}
	}
	return homes
}

// knownSecrets returns the secret values this run knows, longest first, so a secret that
// contains another is replaced whole.
func knownSecrets() []string {
	// The AWS profile name sits in secrets.yaml but isn't a secret, and it's often just "default".
	awsProfile := ""
	if aws := config.ParsedSecretsConfig.AWS; aws != nil {
		awsProfile = aws.Profile
	}

	var secrets []string
	add := func(value string) {
		if value != "" && value != awsProfile {
			secrets = append(secrets, value)
		}
	}

	// Every other string in secrets.yaml is a secret.
	collectStrings(reflect.ValueOf(config.ParsedSecretsConfig), isSecretField, true, add)
	// general.yaml holds the SSH private key once it's read in.
	collectStrings(reflect.ValueOf(config.ParsedGeneralConfig), isSecretField, false, add)

	// Only an environment variable's name says it's a secret, so a short value may be an ordinary word.
	for _, env := range os.Environ() {
		name, value, _ := strings.Cut(env, "=")
		if secretEnvPattern.MatchString(name) && !pathEnvPattern.MatchString(name) && len(value) >= minSecretLength {
			add(value)
		}
	}

	addedSecrets.Lock()
	for _, value := range addedSecrets.values {
		add(value)
	}
	addedSecrets.Unlock()

	// A secret also shows up encoded: in a Kubernetes Secret's data (often with a trailing
	// newline), quoted in JSON, or URL-encoded in a form or query.
	for _, secret := range secrets {
		add(base64.StdEncoding.EncodeToString([]byte(secret)))
		add(base64.StdEncoding.EncodeToString([]byte(secret + "\n")))
		add(url.QueryEscape(secret))
		if quoted, err := json.Marshal(secret); err == nil {
			add(string(quoted[1 : len(quoted)-1]))
		}
	}
	slices.Sort(secrets)
	secrets = slices.Compact(secrets)

	sort.SliceStable(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	return secrets
}

// isSecretField says whether a general.yaml field holds a secret. A path to one doesn't.
func isSecretField(name string) bool {
	if strings.HasSuffix(name, "Path") || strings.HasSuffix(name, "File") || strings.HasSuffix(name, "Name") {
		return false
	}
	return secretNamePattern.MatchString(name)
}

// collectStrings calls add with every string in v that's a secret: a string field whose name
// isSecret accepts, or any string under such a field. It walks structs, pointers, slices and maps.
func collectStrings(v reflect.Value, isSecret func(fieldName string) bool, underSecret bool, add func(string)) {
	switch v.Kind() { //nolint:exhaustive // Only kinds that can hold a string matter.
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			collectStrings(v.Elem(), isSecret, underSecret, add)
		}

	case reflect.Struct:
		for i := range v.NumField() {
			field := v.Type().Field(i)
			if field.IsExported() {
				collectStrings(v.Field(i), isSecret, underSecret || isSecret(field.Name), add)
			}
		}

	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			collectStrings(v.Index(i), isSecret, underSecret, add)
		}

	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			collectStrings(iter.Value(), isSecret, underSecret, add)
		}

	case reflect.String:
		if underSecret {
			add(v.String())
		}
	}
}
