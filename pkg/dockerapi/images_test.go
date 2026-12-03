/**********************************************************************
 * Copyright (C) 2026 Red Hat, Inc.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 *
 * SPDX-License-Identifier: Apache-2.0
 **********************************************************************/

package dockerapi

import (
	"encoding/base64"
	"testing"
)

func TestHasRegistryCredentials(t *testing.T) {
	t.Parallel()

	tests := map[string]bool{
		"":                          false,
		`{}`:                        false,
		`{"username":"user"}`:       true,
		`{"registrytoken":"token"}`: true,
	}
	for body, want := range tests {
		header := ""
		if body != "" {
			header = base64.StdEncoding.EncodeToString([]byte(body))
		}
		if got := hasRegistryCredentials(header); got != want {
			t.Errorf("hasRegistryCredentials(%s) = %v, want %v", body, got, want)
		}
	}
}
