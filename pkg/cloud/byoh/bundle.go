// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package byoh

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

// ErrBundleNotFound means the registry answered, and has no Kubernetes bundle for the requested
// OS and version.
var ErrBundleNotFound = errors.New("no BYOH Kubernetes bundle")

// KubernetesBundleRef is the bundle BYOH's installer pulls on every host:
// <registry>/byoh-bundle-ubuntu_<os version>_<arch>_k8s:<kubernetes version>.
func KubernetesBundleRef(registry, osVersion, arch, k8sVersion string) string {
	if arch == "amd64" {
		arch = "x86-64"
	}
	return fmt.Sprintf("%s/byoh-bundle-ubuntu_%s_%s_k8s:%s", strings.TrimSuffix(registry, "/"), osVersion, arch, k8sVersion)
}

// CheckKubernetesBundle asks the registry (OCI distribution API, anonymously) whether the bundle
// exists. Platform9 publishes bundles for a handful of exact patch versions only, so a cluster at
// any other version would sit waiting for hosts that can never install Kubernetes.
// It returns ErrBundleNotFound when the registry says the bundle doesn't exist, and another error
// when it can't tell.
func CheckKubernetesBundle(ctx context.Context, httpClient *http.Client, ref string) error {
	registry, repoAndTag, ok := strings.Cut(ref, "/")
	if !ok {
		return fmt.Errorf("bundle reference %q has no registry", ref)
	}
	repo, tag, ok := cutLast(repoAndTag, ":")
	if !ok {
		return fmt.Errorf("bundle reference %q has no tag", ref)
	}

	manifestURL := fmt.Sprintf("https://%s/v2/%s/manifests/%s", registry, repo, tag)
	status, _, err := registryRequest(ctx, httpClient, http.MethodHead, manifestURL, repo)
	if err != nil {
		return err
	}
	switch {
	case status == http.StatusOK:
		return nil
	case status == http.StatusNotFound, deniedMeansMissing(registry, status):
		return fmt.Errorf("%w %s", ErrBundleNotFound, ref)
	default:
		return fmt.Errorf("checking %s: registry answered %d", ref, status)
	}
}

// deniedMeansMissing : Quay answers 401 for a repository that doesn't exist, even with a token. Any
// other registry may just need a login this machine doesn't have.
func deniedMeansMissing(registry string, status int) bool {
	return registry == "quay.io" && (status == http.StatusUnauthorized || status == http.StatusForbidden)
}

func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

const manifestAccept = "application/vnd.oci.image.manifest.v1+json, application/vnd.oci.image.index.v1+json, " +
	"application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json"

// registryRequest sends a request to the registry, with an anonymous pull token for repo when the
// registry asks for one. It returns the status and (up to 1 MiB of) the body.
func registryRequest(ctx context.Context, httpClient *http.Client, method, url, repo string) (int, []byte, error) {
	send := func(token string) (*http.Response, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, method, url, http.NoBody)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("Accept", manifestAccept)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, nil, fmt.Errorf("reaching %s: %w", url, err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return resp, body, err
	}

	resp, body, err := send("")
	if err != nil {
		return 0, nil, err
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	if resp.StatusCode != http.StatusUnauthorized || challenge == "" {
		return resp.StatusCode, body, nil
	}

	token, err := anonymousToken(ctx, httpClient, challenge, repo)
	if err != nil {
		return 0, nil, err
	}
	if resp, body, err = send(token); err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

// anonymousToken follows a `Bearer realm=...,service=...` challenge for pull access to repo.
func anonymousToken(ctx context.Context, httpClient *http.Client, challenge, repo string) (string, error) {
	params := parseChallenge(challenge)
	realm := params["realm"]
	if realm == "" {
		return "", fmt.Errorf("registry auth challenge %q has no realm", challenge)
	}

	query := url.Values{}
	if service := params["service"]; service != "" {
		query.Set("service", service)
	}
	query.Set("scope", fmt.Sprintf("repository:%s:pull", repo))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm+"?"+query.Encode(), http.NoBody)
	if err != nil {
		return "", err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("getting a registry token from %s: %w", realm, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("getting a registry token from %s: %s", realm, resp.Status)
	}

	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("decoding the registry token: %w", err)
	}
	if body.Token != "" {
		return body.Token, nil
	}
	return body.AccessToken, nil
}

// parseChallenge parses `Bearer realm="...",service="...",scope="..."`.
func parseChallenge(challenge string) map[string]string {
	params := map[string]string{}
	_, rest, ok := strings.Cut(challenge, " ")
	if !ok || !strings.EqualFold(strings.Fields(challenge)[0], "bearer") {
		return params
	}
	for _, part := range strings.Split(rest, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok {
			params[strings.ToLower(key)] = strings.Trim(value, `"`)
		}
	}
	return params
}

// DefaultBundleCheckClient is used by config validation.
var DefaultBundleCheckClient = &http.Client{Timeout: 15 * time.Second}

// SupportedKubernetesBundleVersions lists the Kubernetes versions the registry has a BYOH bundle
// for, for the Ubuntu release and architecture, newest first, from minimum (vMAJOR.MINOR) on.
func SupportedKubernetesBundleVersions(ctx context.Context, httpClient *http.Client,
	registry, osVersion, arch, minimum string,
) ([]string, error) {
	host, repoAndTag, _ := strings.Cut(KubernetesBundleRef(registry, osVersion, arch, "x"), "/")
	repo, _, _ := cutLast(repoAndTag, ":")

	tagsURL := fmt.Sprintf("https://%s/v2/%s/tags/list", host, repo)
	status, body, err := registryRequest(ctx, httpClient, http.MethodGet, tagsURL, repo)
	if err != nil {
		return nil, err
	}
	switch {
	case status == http.StatusOK:
	case status == http.StatusNotFound, deniedMeansMissing(host, status):
		return nil, nil // No bundle repository for this OS at all.
	default:
		return nil, fmt.Errorf("listing %s: registry answered %d", tagsURL, status)
	}

	var tags struct {
		Tags []string `json:"tags"`
	}
	if err := json.Unmarshal(body, &tags); err != nil {
		return nil, fmt.Errorf("decoding the tags of %s: %w", repo, err)
	}
	return supportedVersions(tags.Tags, minimum), nil
}

// supportedVersions keeps the vMAJOR.MINOR.PATCH tags (no test or pre-release builds) from
// minimum on, newest first.
func supportedVersions(tags []string, minimum string) []string {
	versions := []string{}
	for _, tag := range tags {
		if semver.IsValid(tag) && semver.Canonical(tag) == tag && semver.Prerelease(tag) == "" &&
			semver.Compare(tag, minimum) >= 0 {
			versions = append(versions, tag)
		}
	}
	slices.SortFunc(versions, func(a, b string) int { return semver.Compare(b, a) })
	return versions
}
