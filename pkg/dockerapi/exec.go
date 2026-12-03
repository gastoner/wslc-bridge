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
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/moby/moby/api/types/common"
	"github.com/moby/moby/api/types/container"

	"wslc-bridge/pkg/execstore"
	"wslc-bridge/pkg/process"
)

func (h *Handler) createExec(w http.ResponseWriter, r *http.Request, path string) {
	containerID := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/exec")
	if r.Body == nil {
		writeError(w, http.StatusBadRequest, "request body is required")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 2<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read request body: "+err.Error())
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var request container.ExecCreateRequest
	if err := decodeRequest(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(request.Cmd) == 0 || strings.TrimSpace(request.Cmd[0]) == "" {
		writeError(w, http.StatusBadRequest, "Cmd must contain at least one executable")
		return
	}
	// The guest daemon owns the container's namespaces and supports TTYs, so
	// interactive exec (e.g. a terminal) is served there instead of wslc.exe.
	if request.AttachStdin || request.Tty {
		r.Body = io.NopCloser(bytes.NewReader(raw))
		h.proxy(w, r)
		return
	}
	if request.Privileged || len(request.Env) > 0 || request.WorkingDir != "" || request.User != "" {
		writeError(w, http.StatusNotImplemented, "exec privileged mode and environment/user/working-directory overrides are not supported")
		return
	}
	if !request.AttachStdout && !request.AttachStderr {
		writeError(w, http.StatusBadRequest, "AttachStdout or AttachStderr must be enabled for non-interactive exec")
		return
	}
	running, status, err := h.guestContainerRunning(r, containerID)
	if err != nil {
		writeError(w, status, "guest Docker container inspect failed: "+err.Error())
		return
	}
	if !running {
		writeError(w, http.StatusConflict, "container must be running before creating an exec instance")
		return
	}
	record, err := h.execs.Create(containerID, request.Cmd)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, common.IDResponse{ID: record.ID})
}

func (h *Handler) startExec(w http.ResponseWriter, r *http.Request, path string) {
	id := execIDFromPath(path, "start")
	record, ok := h.execs.Get(id)
	if !ok {
		// Not a wslc.exe exec, so it was created by the guest daemon.
		h.relayGuestUpgrade(w, r, true)
		return
	}
	var request container.ExecStartRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeRequest(r, &request); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	if request.Detach || request.Tty {
		writeError(w, http.StatusNotImplemented, "detached and TTY exec are not supported")
		return
	}
	if !h.beginExec() {
		writeError(w, http.StatusServiceUnavailable, "bridge is shutting down")
		return
	}
	defer h.running.Done()
	record, err := h.execs.Start(id)
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		h.execs.Fail(id)
		writeError(w, http.StatusInternalServerError, "HTTP connection does not support Docker exec streaming")
		return
	}
	connection, buffered, err := hijacker.Hijack()
	if err != nil {
		h.execs.Fail(id)
		return
	}
	defer connection.Close()
	if _, err := buffered.WriteString("HTTP/1.1 101 UPGRADED\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n"); err != nil {
		h.execs.Fail(id)
		return
	}
	if err := buffered.Flush(); err != nil {
		h.execs.Fail(id)
		return
	}
	stream := &dockerStreamWriter{writer: connection}
	stdout := io.Writer(streamForType(stream, 1))
	stderr := io.Writer(streamForType(stream, 2))
	// A hijacked connection no longer cancels r.Context(), so the exec is
	// cancelled explicitly when the client side closes or the bridge shuts
	// down. Exec is non-interactive, so nothing is expected on the read side.
	execCtx, cancel := context.WithCancel(h.execCtx)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, buffered.Reader)
		cancel()
	}()
	exitCode, runErr := h.native.ExecContainer(execCtx, record.ContainerID, record.Cmd, stdout, stderr)
	if runErr != nil {
		var processCommandError *process.CommandError
		if !errors.As(runErr, &processCommandError) || processCommandError.ExitCode < 0 {
			h.execs.Fail(id)
			return
		}
		exitCode = processCommandError.ExitCode
	}
	if err := buffered.Flush(); err != nil {
		h.execs.Fail(id)
		return
	}
	_, _ = h.execs.Complete(id, exitCode)
}

func (h *Handler) inspectExec(w http.ResponseWriter, r *http.Request, path string) {
	id := execIDFromPath(path, "json")
	record, ok := h.execs.Get(id)
	if !ok {
		h.proxy(w, r)
		return
	}
	response := container.ExecInspectResponse{
		ID:            record.ID,
		ContainerID:   record.ContainerID,
		Running:       record.State == execstore.Running,
		ExitCode:      record.ExitCode,
		ProcessConfig: &container.ExecProcessConfig{Entrypoint: firstCommand(record.Cmd), Arguments: remainingCommand(record.Cmd)},
	}
	writeJSON(w, http.StatusOK, response)
}

func firstCommand(command []string) string {
	if len(command) == 0 {
		return ""
	}
	return command[0]
}

func remainingCommand(command []string) []string {
	if len(command) < 2 {
		return []string{}
	}
	return command[1:]
}

type dockerStreamWriter struct {
	writer io.Writer
	mu     sync.Mutex
}

type typedStreamWriter struct {
	parent *dockerStreamWriter
	stream byte
}

func streamForType(parent *dockerStreamWriter, stream byte) io.Writer {
	return typedStreamWriter{parent: parent, stream: stream}
}

func (w typedStreamWriter) Write(value []byte) (int, error) {
	w.parent.mu.Lock()
	defer w.parent.mu.Unlock()
	total := len(value)
	for len(value) > 0 {
		length := len(value)
		if length > 32*1024 {
			length = 32 * 1024
		}
		var header [8]byte
		header[0] = w.stream
		binary.BigEndian.PutUint32(header[4:], uint32(length))
		if _, err := w.parent.writer.Write(header[:]); err != nil {
			return 0, err
		}
		written, err := w.parent.writer.Write(value[:length])
		if err != nil {
			return 0, err
		}
		if written != length {
			return 0, io.ErrShortWrite
		}
		value = value[length:]
	}
	return total, nil
}
