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
	"sort"
	"strings"
	"time"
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
	cut := strings.LastIndex(repoAndTag, ":")
	if cut < 0 {
		return fmt.Errorf("bundle reference %q has no tag", ref)
	}
	repo, tag := repoAndTag[:cut], repoAndTag[cut+1:]

	manifestURL := fmt.Sprintf("https://%s/v2/%s/manifests/%s", registry, repo, tag)
	status, challenge, err := headManifest(ctx, httpClient, manifestURL, "")
	if err != nil {
		return err
	}

	if status == http.StatusUnauthorized && challenge != "" {
		token, err := anonymousToken(ctx, httpClient, challenge, repo)
		if err != nil {
			return err
		}
		status, _, err = headManifest(ctx, httpClient, manifestURL, token)
		if err != nil {
			return err
		}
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

const manifestAccept = "application/vnd.oci.image.manifest.v1+json, application/vnd.oci.image.index.v1+json, " +
	"application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json"

func headManifest(ctx context.Context, httpClient *http.Client, manifestURL, token string) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, manifestURL, http.NoBody)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Accept", manifestAccept)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("reaching %s: %w", manifestURL, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("WWW-Authenticate"), nil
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

// KubernetesBundleVersions lists the Kubernetes versions the registry has a BYOH bundle for, for
// the Ubuntu release and architecture, newest first. Only vMAJOR.MINOR.PATCH tags count.
func KubernetesBundleVersions(ctx context.Context, httpClient *http.Client, registry, osVersion, arch string) ([]string, error) {
	ref := KubernetesBundleRef(registry, osVersion, arch, "x")
	host, repoAndTag, _ := strings.Cut(ref, "/")
	repo := repoAndTag[:strings.LastIndex(repoAndTag, ":")]

	tagsURL := fmt.Sprintf("https://%s/v2/%s/tags/list", host, repo)
	body, status, challenge, err := getJSON(ctx, httpClient, tagsURL, "")
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized && challenge != "" {
		token, err := anonymousToken(ctx, httpClient, challenge, repo)
		if err != nil {
			return nil, err
		}
		if body, status, _, err = getJSON(ctx, httpClient, tagsURL, token); err != nil {
			return nil, err
		}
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

	versions := []*semver{}
	for _, tag := range tags.Tags {
		if v, ok := parseSemver(tag); ok {
			versions = append(versions, v)
		}
	}
	sort.Slice(versions, func(i, j int) bool { return versions[j].less(versions[i]) })

	names := make([]string, 0, len(versions))
	for _, v := range versions {
		names = append(names, v.tag)
	}
	return names, nil
}

func getJSON(ctx context.Context, httpClient *http.Client, url, token string) ([]byte, int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, 0, "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, 0, "", fmt.Errorf("reaching %s: %w", url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, resp.StatusCode, resp.Header.Get("WWW-Authenticate"), err
}

type semver struct {
	tag                 string
	major, minor, patch int
}

func (v *semver) less(other *semver) bool {
	if v.major != other.major {
		return v.major < other.major
	}
	if v.minor != other.minor {
		return v.minor < other.minor
	}
	return v.patch < other.patch
}

// parseSemver accepts vMAJOR.MINOR.PATCH only, so test or pre-release tags don't count as versions.
func parseSemver(tag string) (*semver, bool) {
	var v semver
	if n, err := fmt.Sscanf(tag, "v%d.%d.%d", &v.major, &v.minor, &v.patch); err != nil || n != 3 {
		return nil, false
	}
	if fmt.Sprintf("v%d.%d.%d", v.major, v.minor, v.patch) != tag {
		return nil, false
	}
	v.tag = tag
	return &v, true
}

// SupportedKubernetesBundleVersions is KubernetesBundleVersions without the versions older than
// minimum (vMAJOR.MINOR), which kubeaid-cli no longer bootstraps.
func SupportedKubernetesBundleVersions(ctx context.Context, httpClient *http.Client,
	registry, osVersion, arch, minimum string,
) ([]string, error) {
	versions, err := KubernetesBundleVersions(ctx, httpClient, registry, osVersion, arch)
	if err != nil {
		return nil, err
	}
	floor, ok := parseSemver(minimum + ".0")
	if !ok {
		return versions, nil
	}
	supported := []string{}
	for _, version := range versions {
		if v, _ := parseSemver(version); !v.less(floor) {
			supported = append(supported, version)
		}
	}
	return supported, nil
}
