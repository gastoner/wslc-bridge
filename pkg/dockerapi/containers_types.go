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
	"reflect"
	"slices"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
)

// createRequest is the POST /containers/create body: the Docker API
// container.CreateRequest plus fields that older clients and Podman Desktop send.
type createRequest struct {
	container.Config
	HostConfig       createHostConfig         `json:"HostConfig"`
	NetworkingConfig network.NetworkingConfig `json:"NetworkingConfig"`
	// Removed from container.Config in newer API versions; older clients still send it.
	MacAddress string `json:"MacAddress"`
	// Podman Desktop uses this extension option to request a separate start call after create.
	Start bool `json:"start"`
}

type createHostConfig struct {
	container.HostConfig
	NetworkAliases []string `json:"NetworkAliases"`
}

// unsupportedField returns the JSON name of the first field of the struct value
// that is set but not listed in supported (Go field names). Embedded structs are
// walked so promoted fields such as HostConfig.Resources are checked too.
func unsupportedField(value any, supported ...string) string {
	return firstSetField(reflect.ValueOf(value), supported)
}

func firstSetField(value reflect.Value, supported []string) string {
	valueType := value.Type()
	for index := range valueType.NumField() {
		field := valueType.Field(index)
		if !field.IsExported() {
			continue
		}
		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			if name := firstSetField(value.Field(index), supported); name != "" {
				return name
			}
			continue
		}
		if slices.Contains(supported, field.Name) || isEmpty(value.Field(index)) {
			continue
		}
		if name := strings.Split(field.Tag.Get("json"), ",")[0]; name != "" {
			return name
		}
		return field.Name
	}
	return ""
}

// isEmpty treats zero values, empty maps and slices, nil pointers and pointers
// to zero values as unset, matching clients that send zero-valued defaults such
// as "OomKillDisable": false or "PidsLimit": 0.
func isEmpty(value reflect.Value) bool {
	switch value.Kind() {
	case reflect.Map, reflect.Slice:
		return value.Len() == 0
	case reflect.Pointer, reflect.Interface:
		return value.IsNil() || isEmpty(value.Elem())
	case reflect.Struct:
		for index := range value.NumField() {
			if !isEmpty(value.Field(index)) {
				return false
			}
		}
		return true
	}
	return value.IsZero()
}
