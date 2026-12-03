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
	"runtime"
)

type DoctorResult struct {
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	WSLCVersion string `json:"wslcVersion,omitempty"`
	WSLVersion  string `json:"wslVersion,omitempty"`
	Error       string `json:"error,omitempty"`
	ExitCode    int    `json:"-"`
}

func Doctor(ctx context.Context) DoctorResult {
	return defaultDependencies().doctor(ctx)
}

func (d dependencies) doctor(ctx context.Context) DoctorResult {
	result := DoctorResult{OS: runtime.GOOS, Arch: runtime.GOARCH}
	info, err := d.detectRuntime(ctx)
	if err != nil {
		result.Error = err.Error()
		result.ExitCode = 4
		if exitError, ok := err.(*ExitError); ok {
			result.Error = exitError.Message
			result.ExitCode = exitError.Code
		}
		return result
	}
	result.WSLCVersion = info.WSLCVersion
	result.WSLVersion = info.WSLVersion
	return result
}
