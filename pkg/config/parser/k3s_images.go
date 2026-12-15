// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

//go:embed k3s-images.json
var k3sImagesData []byte

// k3sReleaseTagPattern matches K3s release tags like v1.36.7-k3s1 and captures their major and
// minor version, and patch.
var k3sReleaseTagPattern = regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)-k3s\d+$`)

// K3sImage is the rancher/k3s images kubeaid-cli knows for one Kubernetes minor version.
type K3sImage struct {
	// K8sVersion is the newest patch K3s has released, e.g. "v1.36.7".
	K8sVersion string
	// Tag is its rancher/k3s tag, e.g. "v1.36.7-k3s1".
	Tag string
	// Tags has the tag of every patch K3s has released, keyed by Kubernetes version: "v1.35.0" is
	// "v1.35.0-k3s3", a re-release. A patch K3s skipped, like v1.34.0, isn't in it.
	Tags map[string]string
}

// BuiltInK3sImages returns the K3s images built into kubeaid-cli, keyed by Kubernetes minor version
// ("1.36"). `make fetch-k8s-eol` refreshes them.
func BuiltInK3sImages() (map[string]K3sImage, error) {
	return parseK3sImages(k3sImagesData)
}

func parseK3sImages(data []byte) (map[string]K3sImage, error) {
	var tagsPerCycle map[string][]string
	if err := json.Unmarshal(data, &tagsPerCycle); err != nil {
		return nil, fmt.Errorf("parsing built-in K3s images: %w", err)
	}

	images := make(map[string]K3sImage, len(tagsPerCycle))
	for cycle, tags := range tagsPerCycle {
		image := K3sImage{Tags: make(map[string]string, len(tags))}
		newestPatch := -1
		for _, tag := range tags {
			parts := k3sReleaseTagPattern.FindStringSubmatch(tag)
			if parts == nil || parts[1]+"."+parts[2] != cycle {
				return nil, fmt.Errorf("built-in K3s image for %q is %q, not a K3s release of that minor version", cycle, tag)
			}
			k8sVersion, _, _ := strings.Cut(tag, "-k3s")
			image.Tags[k8sVersion] = tag
			if patch, _ := strconv.Atoi(parts[3]); patch > newestPatch {
				newestPatch, image.K8sVersion, image.Tag = patch, k8sVersion, tag
			}
		}
		if newestPatch < 0 {
			return nil, fmt.Errorf("built-in K3s images for %q are empty", cycle)
		}
		images[cycle] = image
	}
	return images, nil
}
