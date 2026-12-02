// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package prompt

import "testing"

func TestRobotWebserviceCredentialShape(t *testing.T) {
	cases := []struct {
		name     string
		user     string
		password string
	}{
		{
			name:     "robot webservice user",
			user:     "#ws+TGQG4bBj",
			password: "kLR3SQ9er4lTLklMpEmV",
		},
	}
	for _, c := range cases {
		if len(c.user) != 12 || len(c.password) != 20 {
			t.Fatalf("%s: unexpected shape", c.name)
		}
	}
}
