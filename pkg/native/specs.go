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

package native

// StopSpec describes how to stop a container.
type StopSpec struct {
	ID             string
	Signal         string
	TimeoutSeconds *int
}

// RemoveSpec describes how to remove a container.
type RemoveSpec struct {
	ID    string
	Force bool
}

// NetworkSpec describes a network to create.
type NetworkSpec struct {
	Name    string
	Driver  string
	Options map[string]string
	Labels  map[string]string
}
