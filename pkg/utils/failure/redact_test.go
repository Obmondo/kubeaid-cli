// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package failure

import (
	"encoding/base64"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Obmondo/clusteraid/pkg/config"
)

func TestRedactPatterns(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		{
			name:  "private key block",
			input: "key: -----BEGIN OPENSSH PRIVATE KEY-----\nabc\ndef\n-----END OPENSSH PRIVATE KEY----- done", // betterleaks:allow
			want:  "key: -----BEGIN OPENSSH PRIVATE KEY-----[redacted] done",
		},
		{
			name:  "AWS access key ID",
			input: "using AKIAIOSFODNN7EXAMPLE now",
			want:  "using [redacted] now",
		},
		{
			name:  "bearer token",
			input: "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.abc",
			want:  "Authorization: Bearer [redacted]",
		},
		{
			name:  "password attribute",
			input: `failed password="hunter22" user=admin`,
			want:  "failed password=[redacted] user=admin",
		},
		{
			name:  "credentials in a URL",
			input: "cloning https://bot:s3cr3tvalue@git.example.org/repo.git",
			want:  "cloning https://[redacted]@git.example.org/repo.git",
		},
		{
			name:  "JSON password",
			input: `{"password":"topsecret99","user":"admin"}`, // betterleaks:allow // ggignore
			want:  `{"password":[redacted],"user":"admin"}`,
		},
		{
			name:  "underscore-prefixed secret names",
			input: "client_secret=abc123456 aws_secret_access_key = wJalrXUtnFEMI",
			want:  "client_secret=[redacted] aws_secret_access_key = [redacted]",
		},
		{
			name:  "token in a URL query",
			input: "GET https://api.example.org/v1?access_token=abc123456&page=2",
			want:  "GET https://api.example.org/v1?access_token=[redacted]&page=2",
		},
		{
			name:  "token-only URL credentials",
			input: "cloning https://ghp_abcdefghijklmnop@github.com/acme/repo.git",
			want:  "cloning https://[redacted]@github.com/acme/repo.git",
		},
		{
			name:  "base64 private key, as in a kubeconfig or Secret",
			input: "client-key-data: LS0tLS1CRUdJTiBSU0EgUFJJVkFURSBLRVktLS0tLQpNSUlFb3dJQkFBS0NBUUVB", // betterleaks:allow
			want:  "client-key-data: [redacted]",
		},
		{
			name:  "private key cut before its END line",
			input: "logs: -----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA [cut]", // betterleaks:allow
			want:  "logs: -----BEGIN RSA PRIVATE KEY-----[redacted]",
		},
		{
			name:  "GitHub token header",
			input: "Authorization: token ghp_abcdefghijklmnop", // ggignore
			want:  "Authorization: token [redacted]",
		},
		{
			name:  "camelCase secret names",
			input: "clientSecret: abc123456 adminPassword=hunter2hunter2 secretAccessKey: wJalrXUtnFEMI",
			want:  "clientSecret: [redacted] adminPassword=[redacted] secretAccessKey: [redacted]",
		},
		{
			name:  "Docker config auth",
			input: `{"auths":{"ghcr.io":{"auth":"dXNlcjpnaHBfYWJj"}}}`,
			want:  `{"auths":{"ghcr.io":{"auth":[redacted]}}}`,
		},
		{
			name:  "GitHub token on its own",
			input: "token ghp_abcdefghijklmnopqrstuvwxyz0123456789 rejected",
			want:  "token [redacted] rejected",
		},
		{
			name:  "JSON Web Token",
			input: "using eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJzeXN0ZW0ifQ.c2lnbmF0dXJlLWJ5dGVz now", // betterleaks:allow // ggignore
			want:  "using [redacted] now",
		},
		{
			name:  "secret flag with a space",
			input: "kubeadm join 10.0.0.1:6443 --token abcdef.0123456789abcdef --discovery-token-unsafe-skip-ca-verification",
			want:  "kubeadm join 10.0.0.1:6443 --token [redacted] --discovery-token-unsafe-skip-ca-verification",
		},
		{
			name:  "PGP private key",
			input: "-----BEGIN PGP PRIVATE KEY BLOCK-----\nlQOYBF\n-----END PGP PRIVATE KEY BLOCK-----", // betterleaks:allow
			want:  "-----BEGIN PGP PRIVATE KEY BLOCK-----[redacted]",
		},
		{
			name:  "ordinary text",
			input: "Failed installing ArgoCD: context deadline exceeded",
			want:  "Failed installing ArgoCD: context deadline exceeded",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, redact(test.input, nil))
		})
	}
}

func TestRedactHomeDirectory(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || len(home) <= 1 {
		t.Skip("no home directory")
	}
	assert.Equal(t, "reading ~/.config/clusteraid/c1/configs",
		redact("reading "+home+"/.config/clusteraid/c1/configs", nil))
}

func TestKnownSecrets(t *testing.T) {
	previousSecrets, previousGeneral := config.ParsedSecretsConfig, config.ParsedGeneralConfig
	t.Cleanup(func() {
		config.ParsedSecretsConfig, config.ParsedGeneralConfig = previousSecrets, previousGeneral
		addedSecrets.values = nil
	})

	config.ParsedSecretsConfig = &config.SecretsConfig{
		AWS: &config.AWSCredentials{Profile: "default"},
		Hetzner: &config.HetznerCredentials{
			APIToken: "hcloud-token-value",
			Robot:    &config.HetznerRobotCredentials{User: "robot-user", Password: "robot-password"}, // betterleaks:allow
		},
	}
	config.ParsedGeneralConfig = &config.GeneralConfig{}
	config.ParsedGeneralConfig.Cluster.Name = "staging-cluster"

	t.Setenv("KUBEAID_TEST_API_TOKEN", "token-from-the-env")
	t.Setenv("KUBEAID_TEST_SHORT_TOKEN", "abc12")
	AddSecret("token-from-a-flag")
	AddSecret("short")

	secrets := knownSecrets()

	assert.Contains(t, secrets, "hcloud-token-value")
	assert.Contains(t, secrets, "robot-user")
	assert.Contains(t, secrets, "robot-password")
	assert.Contains(t, secrets, "token-from-the-env")
	assert.Contains(t, secrets, "token-from-a-flag")
	assert.NotContains(t, secrets, "default", "the AWS profile name isn't a secret")
	assert.NotContains(t, secrets, "staging-cluster", "general.yaml fields aren't secrets by default")
	assert.Contains(t, secrets, "short", "a value given to AddSecret is a secret whatever its length")
	assert.NotContains(t, secrets, "abc12", "a short environment value may be an ordinary word")

	for i := 1; i < len(secrets); i++ {
		assert.GreaterOrEqual(t, len(secrets[i-1]), len(secrets[i]), "longest first")
	}

	assert.Equal(t, "login [redacted] failed", redact("login robot-password failed", secrets))
	assert.Equal(t, "data: [redacted]", redact("data: cm9ib3QtcGFzc3dvcmQ=", secrets), "base64 of a known secret")
	assert.Equal(t, "data: [redacted]", redact("data: cm9ib3QtcGFzc3dvcmQK", secrets),
		"base64 of a known secret with a trailing newline, as in a Kubernetes Secret")
}

func TestKnownSecretsInJSON(t *testing.T) {
	previousSecrets := config.ParsedSecretsConfig
	t.Cleanup(func() { config.ParsedSecretsConfig = previousSecrets })
	config.ParsedSecretsConfig = &config.SecretsConfig{
		Keycloak: &config.KeycloakCredentials{AdminPassword: `pa"ss\word1`}, // betterleaks:allow
	}

	secrets := knownSecrets()
	assert.Equal(t, `{"admin":"[redacted]"}`, redact(`{"admin":"pa\"ss\\word1"}`, secrets),
		"a secret with quotes or backslashes is also found JSON-escaped")
}

func TestIsSecretField(t *testing.T) {
	assert.True(t, isSecretField("PrivateKey"))
	assert.True(t, isSecretField("AdminPassword"))
	assert.True(t, isSecretField("CloudflareAPIToken"))
	assert.False(t, isSecretField("PrivateKeyFilePath"), "a path to a secret isn't a secret")
	assert.False(t, isSecretField("SealedSecretsBackupsBucketName"))
	assert.False(t, isSecretField("Name"))
}

func TestKnownSecretsURLEncoded(t *testing.T) {
	previousSecrets := config.ParsedSecretsConfig
	t.Cleanup(func() { config.ParsedSecretsConfig = previousSecrets })
	config.ParsedSecretsConfig = &config.SecretsConfig{
		Hetzner: &config.HetznerCredentials{Robot: &config.HetznerRobotCredentials{User: "robot-user", Password: "p@ss/w0rd+x9"}}, // betterleaks:allow // ggignore
	}

	assert.Equal(t, "user=[redacted]&password=[redacted]",
		redact("user=robot-user&password=p%40ss%2Fw0rd%2Bx9", knownSecrets()), "a known secret URL-encoded in a form") // ggignore
}

func TestPathVariablesArentSecrets(t *testing.T) {
	t.Setenv("KUBEAID_TEST_SSH_KEY_PATH", "/opt/keys/deploy-key")
	t.Setenv("KUBEAID_TEST_API_KEY", "a-real-api-key-value")

	secrets := knownSecrets()
	assert.NotContains(t, secrets, "/opt/keys/deploy-key", "a variable that names a path holds no secret")
	assert.Contains(t, secrets, "a-real-api-key-value")
}

// A secret inside a bigger base64 value, like a whole values file in a Kubernetes Secret, or a
// Docker config whose "auth" holds it, is found by decoding the value.
func TestRedactBase64InsideBiggerValues(t *testing.T) {
	secrets := []string{"robot-password"}
	valuesFile := base64.StdEncoding.EncodeToString([]byte("robot:\n  user: robot-user\n  password: robot-password\n")) // ggignore
	assert.Equal(t, "values.yaml: [redacted]", redact("values.yaml: "+valuesFile, secrets))

	auth := base64.StdEncoding.EncodeToString([]byte("robot-user:robot-password")) // ggignore
	dockerConfig := base64.StdEncoding.EncodeToString([]byte(`{"auths":{"registry.example.com":{"auth":"` + auth + `"}}}`))
	assert.Equal(t, ".dockerconfigjson: [redacted]", redact(".dockerconfigjson: "+dockerConfig, secrets))

	urlSafe := base64.RawURLEncoding.EncodeToString([]byte("user robot-password ~~>>"))
	assert.Equal(t, "state=[redacted]", redact("state="+urlSafe, secrets), "URL-safe base64")

	assert.Equal(t, "apps kubeaid-config-enableit-cluster synced",
		redact("apps kubeaid-config-enableit-cluster synced", secrets), "a long name isn't base64 text")
	harmless := base64.StdEncoding.EncodeToString([]byte("nothing secret in this one"))
	assert.Equal(t, "data: "+harmless, redact("data: "+harmless, secrets), "base64 without a secret stays")
}
