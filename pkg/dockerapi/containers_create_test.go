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
	"encoding/json"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"

	"wslc-bridge/pkg/native"
)

func mustPort(t *testing.T, value string) network.Port {
	t.Helper()
	port, err := network.ParsePort(value)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestBuildContainerSpecMapsWindowsBindAndPublishedPorts(t *testing.T) {
	t.Parallel()

	request := createRequest{
		Config: container.Config{
			Image: "alpine:3.20",
			Cmd:   []string{"sh", "-c", "cat /data/file"},
		},
		HostConfig: createHostConfig{HostConfig: container.HostConfig{
			Binds: []string{`C:\Users\test user\files:/data:ro`},
			PortBindings: network.PortMap{
				mustPort(t, "80/tcp"): {{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: "0"}},
			},
		}},
	}
	spec, err := buildContainerSpec(request, "bridge-test")
	if err != nil {
		t.Fatal(err)
	}
	want := native.ContainerSpec{
		Name:    "bridge-test",
		Image:   "alpine:3.20",
		Publish: []string{"127.0.0.1::80/tcp"},
		Volumes: []string{`C:\Users\test user\files:/data:ro`},
		Cmd:     []string{"sh", "-c", "cat /data/file"},
	}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("buildContainerSpec() = %#v, want %#v", spec, want)
	}
}

func TestBuildContainerSpecRejectsUnsupportedHostConfigNamingField(t *testing.T) {
	t.Parallel()

	var request createRequest
	if err := json.Unmarshal([]byte(`{"Image":"alpine","HostConfig":{"CgroupnsMode":"host"}}`), &request); err != nil {
		t.Fatal(err)
	}
	_, err := buildContainerSpec(request, "")
	if err == nil || !strings.Contains(err.Error(), "CgroupnsMode") {
		t.Fatalf("expected unsupported host config error naming CgroupnsMode, got %v", err)
	}
}

func TestBuildContainerSpecAcceptsZeroValuedClientDefaults(t *testing.T) {
	t.Parallel()

	var request createRequest
	body := `{"Image":"alpine","HostConfig":{"ConsoleSize":[0,0],"LogConfig":{"Type":"","Config":{}},"Init":null},"NetworkingConfig":{"EndpointsConfig":{"testnet":{"IPAMConfig":{}}}}}`
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatal(err)
	}
	if _, err := buildContainerSpec(request, ""); err != nil {
		t.Fatalf("buildContainerSpec() rejected zero-valued defaults: %v", err)
	}
}

func TestBuildContainerSpecIgnoresDockerCLIAttachDefaults(t *testing.T) {
	t.Parallel()

	var request createRequest
	body := `{"Image":"alpine","AttachStdin":true,"AttachStdout":true,"AttachStderr":true,"StdinOnce":true,"OpenStdin":true,"Tty":true,"HostConfig":{"ConsoleSize":[24,80],"RestartPolicy":{"Name":"no"},"MemorySwappiness":-1}}`
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatal(err)
	}
	spec, err := buildContainerSpec(request, "")
	if err != nil {
		t.Fatalf("buildContainerSpec() rejected Docker CLI attach defaults: %v", err)
	}
	if !reflect.DeepEqual(spec, native.ContainerSpec{Image: "alpine", Interactive: true, TTY: true}) {
		t.Fatalf("unexpected spec: %#v", spec)
	}
}

func TestBuildContainerSpecAcceptsPodmanDesktopStartControlWithoutStartingContainer(t *testing.T) {
	t.Parallel()

	var request createRequest
	if err := json.Unmarshal([]byte(`{"Image":"alpine","start":true}`), &request); err != nil {
		t.Fatal(err)
	}
	if !request.Start {
		t.Fatal("expected the Podman Desktop start option to be decoded")
	}
	spec, err := buildContainerSpec(request, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(spec, native.ContainerSpec{Image: "alpine"}) {
		t.Fatalf("create request unexpectedly started the container or changed the spec: %#v", spec)
	}
}

func TestBuildContainerSpecRejectsUnsupportedMeaningfulSemantics(t *testing.T) {
	t.Parallel()

	tests := []createRequest{
		{Config: container.Config{Image: "alpine", Entrypoint: []string{"one", "two"}}},
		{Config: container.Config{Image: "alpine"}, HostConfig: createHostConfig{HostConfig: container.HostConfig{Privileged: true}}},
		{Config: container.Config{Image: "alpine"}, HostConfig: createHostConfig{HostConfig: container.HostConfig{RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyAlways}}}},
		{Config: container.Config{Image: "alpine", StopTimeout: new(int)}},
		{Config: container.Config{Image: "alpine"}, HostConfig: createHostConfig{HostConfig: container.HostConfig{Init: new(bool)}}},
	}
	for _, request := range tests {
		if _, err := buildContainerSpec(request, ""); err == nil {
			t.Fatalf("buildContainerSpec(%#v) accepted unsupported options", request)
		}
	}
}

func TestBuildContainerSpecReadsMountsFromHostConfig(t *testing.T) {
	t.Parallel()

	request := createRequest{
		Config: container.Config{Image: "alpine"},
		HostConfig: createHostConfig{HostConfig: container.HostConfig{
			Mounts: []mount.Mount{{Type: mount.TypeBind, Source: `C:\tmp\input`, Target: "/data", ReadOnly: true}},
		}},
	}
	spec, err := buildContainerSpec(request, "")
	if err != nil {
		t.Fatal(err)
	}
	want := native.ContainerSpec{Image: "alpine", Volumes: []string{`C:\tmp\input:/data:ro`}}
	if !reflect.DeepEqual(spec, want) {
		t.Fatalf("unexpected mapped spec: %#v", spec)
	}
}

func TestBuildContainerSpecResolvesNetworkAndConvertsNanoCPUs(t *testing.T) {
	t.Parallel()

	request := createRequest{
		Config: container.Config{Image: "alpine"},
		HostConfig: createHostConfig{HostConfig: container.HostConfig{
			Resources: container.Resources{NanoCPUs: 1.5e9},
		}},
		NetworkingConfig: network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				"testnet": {Aliases: []string{"alias"}},
			},
		},
	}
	spec, err := buildContainerSpec(request, "")
	if err != nil {
		t.Fatal(err)
	}
	if spec.Network != "testnet" {
		t.Fatalf("spec.Network = %q, want testnet", spec.Network)
	}
	if !reflect.DeepEqual(spec.NetworkAliases, []string{"alias"}) {
		t.Fatalf("spec.NetworkAliases = %q, want [alias]", spec.NetworkAliases)
	}
	if spec.CPUS != 1.5 {
		t.Fatalf("spec.CPUS = %v, want 1.5", spec.CPUS)
	}
}

func TestDockerPublishSpecRejectsInvalidAddressAndPort(t *testing.T) {
	t.Parallel()

	var request createRequest
	if err := json.Unmarshal([]byte(`{"Image":"alpine","HostConfig":{"PortBindings":{"80/tcp":[{"HostIp":"not-an-ip"}]}}}`), &request); err == nil {
		t.Fatal("expected invalid address to fail")
	}
	port := mustPort(t, "80/tcp")
	if _, err := dockerPublishSpec(port, network.PortBinding{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: "65536"}); err == nil {
		t.Fatal("expected invalid host port to fail")
	}
	if _, err := dockerPublishSpec(port, network.PortBinding{HostIP: netip.MustParseAddr("::1")}); err == nil {
		t.Fatal("expected IPv6 host IP to fail")
	}
}

func TestUnsupportedField(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value any
		want  string
	}{
		{name: "supported field set", value: container.HostConfig{Binds: []string{"a:/b"}}, want: ""},
		{name: "unsupported field set", value: container.HostConfig{Privileged: true}, want: "Privileged"},
		{name: "embedded field uses JSON name", value: container.HostConfig{Resources: container.Resources{CPUShares: 2}}, want: "CpuShares"},
		{name: "empty map", value: container.HostConfig{Sysctls: map[string]string{}}, want: ""},
		{name: "pointer to empty struct", value: network.EndpointSettings{IPAMConfig: &network.EndpointIPAMConfig{}}, want: ""},
		{name: "pointer to zero scalar", value: container.HostConfig{Resources: container.Resources{OomKillDisable: new(bool)}}, want: ""},
		{name: "port key set", value: container.Config{ExposedPorts: network.PortSet{mustPort(t, "80/tcp"): {}}}, want: "ExposedPorts"},
	}
	for _, test := range tests {
		if got := unsupportedField(test.value, "Binds"); got != test.want {
			t.Errorf("%s: unsupportedField() = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestMapBindPreservesDriveColonAndSpaces(t *testing.T) {
	t.Parallel()

	got, err := mapBind(`D:\work dir\src:/app:rw`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, `D:\work dir\src:/app:`) {
		t.Fatalf("mapBind() = %q, expected Windows drive path intact", got)
	}
}

func TestMapBindRejectsUnsupportedModeNamingTheMode(t *testing.T) {
	t.Parallel()

	_, err := mapBind(`C:\src:/app:z`)
	if err == nil || err.Error() != `bind mode "z" is unsupported; use ro or rw` {
		t.Fatalf("mapBind() error = %v, want the unsupported mode named", err)
	}
}
