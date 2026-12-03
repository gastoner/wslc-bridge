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
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// attachContainer forwards POST /containers/{id}/attach to the guest daemon,
// which owns the container's stdio, and relays the hijacked stream both ways.
func (h *Handler) attachContainer(w http.ResponseWriter, r *http.Request) {
	attachStdin, _ := strconv.ParseBool(r.URL.Query().Get("stdin"))
	h.relayGuestUpgrade(w, r, attachStdin)
}

// relayGuestUpgrade forwards an upgrading request (attach, interactive exec
// start) to the guest daemon and relays the hijacked stream both ways.
func (h *Handler) relayGuestUpgrade(w http.ResponseWriter, r *http.Request, stdinAttached bool) {
	if !h.beginExec() {
		writeError(w, http.StatusServiceUnavailable, "bridge is shutting down")
		return
	}
	defer h.running.Done()
	// A hijacked connection no longer cancels r.Context(); Shutdown cancels this.
	ctx, cancel := context.WithCancel(h.execCtx)
	defer cancel()
	upstream := r.Clone(ctx)
	// Always upgrade towards the guest so stdin can flow even for clients
	// that use the pre-upgrade hijack form.
	upstream.Header.Set("Connection", "Upgrade")
	upstream.Header.Set("Upgrade", "tcp")
	response, err := h.doGuest(ctx, upstream)
	if err != nil {
		writeError(w, http.StatusBadGateway, "guest Docker API request failed: "+err.Error())
		return
	}
	defer response.Body.Close()
	stream, ok := response.Body.(io.ReadWriteCloser)
	if response.StatusCode != http.StatusSwitchingProtocols || !ok {
		copyResponseHeaders(w.Header(), response.Header)
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, response.Body)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		writeError(w, http.StatusInternalServerError, "HTTP connection does not support Docker attach streaming")
		return
	}
	connection, buffered, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer connection.Close()
	contentType := response.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/vnd.docker.raw-stream"
	}
	status := "HTTP/1.1 200 OK\r\nContent-Type: " + contentType + "\r\n\r\n"
	if strings.EqualFold(r.Header.Get("Upgrade"), "tcp") {
		status = "HTTP/1.1 101 UPGRADED\r\nContent-Type: " + contentType + "\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"
	}
	if _, err := buffered.WriteString(status); err != nil {
		return
	}
	if err := buffered.Flush(); err != nil {
		return
	}
	input, output := make(chan struct{}), make(chan struct{})
	go func() {
		_, _ = io.Copy(stream, buffered.Reader)
		close(input)
	}()
	go func() {
		_, _ = io.Copy(connection, stream)
		close(output)
	}()
	// Without stdin, clients half-close right away, so only output or Shutdown ends the stream.
	// shortcut: a stdin half-close ends the whole stream because the guest stream cannot
	// half-close; propagate CloseWrite if piped-stdin output tails get cut off.
	var inputDone <-chan struct{}
	if stdinAttached {
		inputDone = input
	}
	select {
	case <-output:
	case <-inputDone:
	case <-ctx.Done():
	}
}
