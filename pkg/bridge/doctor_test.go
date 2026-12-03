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

package bridge

import (
	"context"
	"strings"
	"testing"
)

func TestDoctorReportsHealthyRuntime(t *testing.T) {
	t.Parallel()

	result := fakeDependencies(t, healthyRunner()).doctor(context.Background())
	if result.Error != "" || result.ExitCode != 0 {
		t.Fatalf("doctor() = %#v, want a healthy result", result)
	}
	if result.WSLCVersion != "1.2.3" || result.WSLVersion != "2.9.3" {
		t.Fatalf("doctor() versions = %#v", result)
	}
}

func TestDoctorReportsFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		goos        string
		wantCode    int
		wantMessage string
	}{
		{name: "runtime unavailable", goos: "linux", wantCode: 4, wantMessage: "only runs on Windows"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			deps := fakeDependencies(t, healthyRunner())
			if test.goos != "" {
				deps.goos = test.goos
			}
			result := deps.doctor(context.Background())
			if result.ExitCode != test.wantCode || !strings.Contains(result.Error, test.wantMessage) {
				t.Fatalf("doctor() = %#v, want exit code %d and an error containing %q", result, test.wantCode, test.wantMessage)
			}
		})
	}
}
