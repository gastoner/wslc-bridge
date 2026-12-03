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
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"

	"wslc-bridge/pkg/native"
)

func (h *Handler) createContainer(w http.ResponseWriter, r *http.Request) {
	var request createRequest
	if err := decodeRequest(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	request.Image = strings.TrimSpace(request.Image)
	spec, err := buildContainerSpec(request, r.URL.Query().Get("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// WSLC create implicitly pulls a missing image. Preflight against the guest
	// image API to preserve Docker's create-without-pull behavior in the common case.
	imageInspect := r.Clone(r.Context())
	imageInspect.Method = http.MethodGet
	imageInspect.URL = cloneURL(r.URL)
	imageInspect.URL.Path = "/images/" + request.Image + "/json"
	imageInspect.URL.RawPath = ""
	imageInspect.Body = nil
	imageInspect.ContentLength = 0
	imageResponse, imageErr := h.doGuest(r.Context(), imageInspect)
	if imageErr != nil {
		writeError(w, http.StatusBadGateway, "could not verify image before create: "+imageErr.Error())
		return
	}
	_ = imageResponse.Body.Close()
	if imageResponse.StatusCode == http.StatusNotFound {
		writeError(w, http.StatusNotFound, "image must be pulled before container create")
		return
	}
	if imageResponse.StatusCode < 200 || imageResponse.StatusCode >= 300 {
		writeError(w, http.StatusBadGateway, "guest Docker image inspect returned "+imageResponse.Status)
		return
	}
	id, err := h.native.CreateContainer(r.Context(), spec)
	if err != nil {
		writeError(w, commandStatus(err), "wslc container create failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, container.CreateResponse{ID: id, Warnings: []string{}})
}

// buildContainerSpec validates the Docker request against the feature set
// WSLC supports and translates it into a native.ContainerSpec. Docker
// semantics live here; wslc.exe argument construction lives in pkg/native.
func buildContainerSpec(request createRequest, name string) (native.ContainerSpec, error) {
	image := strings.TrimSpace(request.Image)
	if image == "" {
		return native.ContainerSpec{}, errors.New("Image is required")
	}
	if name != "" && !validNamePattern.MatchString(name) {
		return native.ContainerSpec{}, errors.New("container name contains unsupported characters")
	}
	if request.Healthcheck != nil {
		return native.ContainerSpec{}, errors.New("container health checks are not supported by WSLC 2.9.3")
	}
	if len(request.Volumes) > 0 {
		return native.ContainerSpec{}, errors.New("anonymous volume declarations are not supported; specify a Windows bind or named volume")
	}
	if len(request.Entrypoint) > 1 {
		return native.ContainerSpec{}, errors.New("WSLC supports only a single entrypoint value")
	}
	// An explicit StopTimeout or Init is meaningful even when zero or false.
	if request.MacAddress != "" || request.StopTimeout != nil || request.HostConfig.Init != nil {
		return native.ContainerSpec{}, errors.New("requested container configuration is not supported by WSLC v1")
	}
	// Attach flags, StdinOnce and ConsoleSize only shape the client's attach
	// session, which the guest daemon serves, so they are accepted and ignored.
	if field := unsupportedField(request.Config, "Hostname", "Domainname", "User", "Image", "ExposedPorts", "Tty", "OpenStdin", "AttachStdin", "AttachStdout", "AttachStderr", "StdinOnce", "Env", "Cmd", "WorkingDir", "Entrypoint", "Labels", "StopSignal"); field != "" {
		return native.ContainerSpec{}, fmt.Errorf("container config field %q is not supported by WSLC v1", field)
	}
	hostConfig := request.HostConfig.HostConfig
	// The Docker CLI always sends the "no" restart policy, which means unset.
	if hostConfig.RestartPolicy.IsNone() {
		hostConfig.RestartPolicy = container.RestartPolicy{}
	}
	// The Docker CLI always sends MemorySwappiness -1, which means unset.
	if hostConfig.MemorySwappiness != nil && *hostConfig.MemorySwappiness == -1 {
		hostConfig.MemorySwappiness = nil
	}
	if field := unsupportedField(hostConfig, "Binds", "Mounts", "PortBindings", "PublishAllPorts", "NetworkMode", "DNS", "DNSOptions", "DNSSearch", "Tmpfs", "ShmSize", "Memory", "NanoCPUs", "Ulimits", "ConsoleSize"); field != "" {
		return native.ContainerSpec{}, fmt.Errorf("HostConfig field %q is not supported by WSLC v1", field)
	}
	if hostConfig.Memory < 0 || hostConfig.NanoCPUs < 0 || hostConfig.ShmSize < 0 {
		return native.ContainerSpec{}, errors.New("memory, NanoCPUs, and ShmSize must not be negative")
	}
	if err := validateExposedPorts(request.ExposedPorts, hostConfig.PortBindings, hostConfig.PublishAllPorts); err != nil {
		return native.ContainerSpec{}, err
	}
	networkMode := strings.TrimSpace(string(hostConfig.NetworkMode))
	if networkMode == "host" || strings.HasPrefix(networkMode, "container:") || networkMode == "none" {
		return native.ContainerSpec{}, fmt.Errorf("network mode %q is not supported", networkMode)
	}
	if networkMode == "default" {
		networkMode = "bridge"
	}
	spec := native.ContainerSpec{
		Name:            name,
		Image:           image,
		Hostname:        request.Hostname,
		Domainname:      request.Domainname,
		User:            request.User,
		WorkingDir:      request.WorkingDir,
		StopSignal:      request.StopSignal,
		Env:             append([]string(nil), request.Env...),
		Labels:          request.Labels,
		NetworkAliases:  append([]string(nil), request.HostConfig.NetworkAliases...),
		DNSSearch:       append([]string(nil), hostConfig.DNSSearch...),
		DNSOptions:      append([]string(nil), hostConfig.DNSOptions...),
		Memory:          hostConfig.Memory,
		CPUS:            float64(hostConfig.NanoCPUs) / 1e9,
		ShmSize:         hostConfig.ShmSize,
		Interactive:     request.OpenStdin,
		TTY:             request.Tty,
		PublishAllPorts: hostConfig.PublishAllPorts,
		Cmd:             append([]string(nil), request.Cmd...),
	}
	for _, address := range hostConfig.DNS {
		spec.DNS = append(spec.DNS, address.String())
	}
	if len(request.Entrypoint) == 1 {
		spec.Entrypoint = request.Entrypoint[0]
	}
	for _, value := range spec.Env {
		if !strings.Contains(value, "=") {
			return native.ContainerSpec{}, fmt.Errorf("environment entry %q must include an explicit value", value)
		}
	}
	for _, value := range hostConfig.Ulimits {
		if value == nil || value.Name == "" {
			return native.ContainerSpec{}, errors.New("ulimit Name is required")
		}
		spec.Ulimits = append(spec.Ulimits, native.Ulimit{Name: value.Name, Soft: value.Soft, Hard: value.Hard})
	}
	if networkMode != "" && networkMode != "bridge" {
		spec.Network = networkMode
	}
	if len(request.NetworkingConfig.EndpointsConfig) > 1 {
		return native.ContainerSpec{}, errors.New("multiple network attachments are not supported")
	}
	endpointNetworks := make([]string, 0, len(request.NetworkingConfig.EndpointsConfig))
	for networkName := range request.NetworkingConfig.EndpointsConfig {
		endpointNetworks = append(endpointNetworks, networkName)
	}
	sort.Strings(endpointNetworks)
	for _, networkName := range endpointNetworks {
		endpoint := request.NetworkingConfig.EndpointsConfig[networkName]
		if endpoint == nil {
			endpoint = &network.EndpointSettings{}
		}
		if field := unsupportedField(*endpoint, "Aliases"); field != "" {
			return native.ContainerSpec{}, fmt.Errorf("network endpoint field %q is not supported", field)
		}
		if networkMode != "" && networkMode != "bridge" && networkMode != networkName {
			return native.ContainerSpec{}, errors.New("multiple network attachments are not supported")
		}
		if networkName != "bridge" && networkName != networkMode {
			spec.Network = networkName
		}
		spec.NetworkAliases = append(spec.NetworkAliases, endpoint.Aliases...)
	}
	portKeys := make([]network.Port, 0, len(hostConfig.PortBindings))
	for key := range hostConfig.PortBindings {
		portKeys = append(portKeys, key)
	}
	slices.SortFunc(portKeys, func(a, b network.Port) int { return strings.Compare(a.String(), b.String()) })
	for _, key := range portKeys {
		for _, binding := range hostConfig.PortBindings[key] {
			publish, err := dockerPublishSpec(key, binding)
			if err != nil {
				return native.ContainerSpec{}, err
			}
			spec.Publish = append(spec.Publish, publish)
		}
	}
	for _, bind := range hostConfig.Binds {
		mapped, err := mapBind(bind)
		if err != nil {
			return native.ContainerSpec{}, err
		}
		spec.Volumes = append(spec.Volumes, mapped)
	}
	for _, m := range hostConfig.Mounts {
		if m.Type != mount.TypeBind && m.Type != mount.TypeVolume {
			return native.ContainerSpec{}, fmt.Errorf("mount type %q is not supported", m.Type)
		}
		if m.Source == "" || m.Target == "" || !strings.HasPrefix(m.Target, "/") {
			return native.ContainerSpec{}, errors.New("mount Source and Target are required")
		}
		if unsupportedField(m, "Type", "Source", "Target", "ReadOnly") != "" {
			return native.ContainerSpec{}, errors.New("mount propagation, consistency, volume, and tmpfs options are not supported")
		}
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		spec.Volumes = append(spec.Volumes, m.Source+":"+m.Target+":"+mode)
	}
	tmpfsTargets := make([]string, 0, len(hostConfig.Tmpfs))
	for target := range hostConfig.Tmpfs {
		tmpfsTargets = append(tmpfsTargets, target)
	}
	sort.Strings(tmpfsTargets)
	for _, target := range tmpfsTargets {
		options := hostConfig.Tmpfs[target]
		value := target
		if options != "" {
			value += ":" + options
		}
		spec.Tmpfs = append(spec.Tmpfs, value)
	}
	return spec, nil
}

func dockerPublishSpec(port network.Port, binding network.PortBinding) (string, error) {
	if !port.IsValid() || (port.Proto() != network.TCP && port.Proto() != network.UDP) {
		return "", fmt.Errorf("published container port %q is invalid", port.String())
	}
	hostIP := binding.HostIP.Unmap()
	if !hostIP.IsValid() {
		hostIP = netip.IPv4Unspecified()
	}
	if !hostIP.Is4() {
		return "", fmt.Errorf("IPv6 published host IP %q is not supported by WSLC v1", hostIP)
	}
	hostPort := strings.TrimSpace(binding.HostPort)
	if hostPort == "0" {
		hostPort = ""
	}
	if hostPort != "" {
		value, err := strconv.Atoi(hostPort)
		if err != nil || value < 1 || value > 65535 {
			return "", fmt.Errorf("published host port %q must be between 1 and 65535 or empty for dynamic allocation", hostPort)
		}
	}
	return fmt.Sprintf("%s:%s:%d/%s", hostIP, hostPort, port.Num(), port.Proto()), nil
}

func validateExposedPorts(exposed network.PortSet, bindings network.PortMap, publishAll bool) error {
	for port := range exposed {
		if _, published := bindings[port]; published || publishAll {
			continue
		}
		return fmt.Errorf("exposed port %q has no WSLC CLI mapping; publish it explicitly or use PublishAllPorts", port.String())
	}
	return nil
}

func mapBind(value string) (string, error) {
	separator := strings.Index(value, ":")
	if separator == 1 && len(value) > 2 && ((value[0] >= 'A' && value[0] <= 'Z') || (value[0] >= 'a' && value[0] <= 'z')) {
		separator = strings.Index(value[2:], ":")
		if separator >= 0 {
			separator += 2
		}
	}
	if separator <= 0 || separator == len(value)-1 {
		return "", fmt.Errorf("bind %q must be source:container-path[:ro|rw]", value)
	}
	source := value[:separator]
	parts := strings.Split(value[separator+1:], ":")
	if len(parts) < 1 || len(parts) > 2 || !strings.HasPrefix(parts[0], "/") {
		return "", fmt.Errorf("bind %q must use an absolute container path and optional ro/rw mode", value)
	}
	mode := "rw"
	if len(parts) == 2 {
		mode = parts[1]
	}
	if mode != "ro" && mode != "rw" {
		return "", fmt.Errorf("bind mode %q is unsupported; use ro or rw", mode)
	}
	return source + ":" + parts[0] + ":" + mode, nil
}
