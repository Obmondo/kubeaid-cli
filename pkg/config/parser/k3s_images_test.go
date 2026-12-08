// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package parser

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseK3sImages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name, data, wantErr string
		want                map[string]K3sImage
	}{
		{
			name: "reads one image per cycle",
			data: `{"1.36": "v1.36.7-k3s1", "1.37": "v1.37.3-k3s2"}`,
			want: map[string]K3sImage{
				"1.36": {K8sVersion: "v1.36.7", Tag: "v1.36.7-k3s1"},
				"1.37": {K8sVersion: "v1.37.3", Tag: "v1.37.3-k3s2"},
			},
		},
		{
			name:    "rejects a tag of another cycle",
			data:    `{"1.36": "v1.37.3-k3s1"}`,
			wantErr: `"1.36"`,
		},
		{
			name:    "rejects a tag that isn't a K3s release",
			data:    `{"1.36": "v1.36.7-rc1-k3s1"}`,
			wantErr: `"1.36"`,
		},
		{
			name:    "rejects invalid JSON",
			data:    `[`,
			wantErr: "parsing built-in K3s images",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := parseK3sImages([]byte(tc.data))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// A built-in cycle missing from the EOL data would fail validation once picked.
func TestBuiltInK3sImages_EmbeddedFileMatchesEOLData(t *testing.T) {
	t.Parallel()

	images, err := BuiltInK3sImages()
	require.NoError(t, err)
	require.NotEmpty(t, images)

	lifecycles, err := loadK8sLifecycles()
	require.NoError(t, err)
	for cycle := range images {
		assert.Contains(t, lifecycles, cycle)
	}
}
