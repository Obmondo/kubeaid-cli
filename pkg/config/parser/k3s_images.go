// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

//go:embed k3s-images.json
var k3sImagesData []byte

// k3sReleaseTagPattern matches K3s release tags like v1.36.7-k3s1 and captures their major and
// minor version.
var k3sReleaseTagPattern = regexp.MustCompile(`^v(\d+)\.(\d+)\.\d+-k3s\d+$`)

// K3sImage is the rancher/k3s image kubeaid-cli runs for one Kubernetes minor version.
type K3sImage struct {
	// K8sVersion is the Kubernetes version the image runs, e.g. "v1.36.7".
	K8sVersion string
	// Tag is the image's rancher/k3s tag, e.g. "v1.36.7-k3s1".
	Tag string
}

// BuiltInK3sImages returns the K3s images built into kubeaid-cli, keyed by Kubernetes minor version
// ("1.36"). `make fetch-k8s-eol` refreshes them.
func BuiltInK3sImages() (map[string]K3sImage, error) {
	return parseK3sImages(k3sImagesData)
}

func parseK3sImages(data []byte) (map[string]K3sImage, error) {
	var tags map[string]string
	if err := json.Unmarshal(data, &tags); err != nil {
		return nil, fmt.Errorf("parsing built-in K3s images: %w", err)
	}

	images := make(map[string]K3sImage, len(tags))
	for cycle, tag := range tags {
		parts := k3sReleaseTagPattern.FindStringSubmatch(tag)
		if parts == nil || parts[1]+"."+parts[2] != cycle {
			return nil, fmt.Errorf("built-in K3s image for %q is %q, not a K3s release of that minor version", cycle, tag)
		}
		k8sVersion, _, _ := strings.Cut(tag, "-k3s")
		images[cycle] = K3sImage{K8sVersion: k8sVersion, Tag: tag}
	}
	return images, nil
}
