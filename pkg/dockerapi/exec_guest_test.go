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
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInteractiveExecCreateIsProxiedToTheGuest(t *testing.T) {
	t.Parallel()

	const body = `{"AttachStdin":true,"AttachStdout":true,"AttachStderr":true,"Tty":true,"Cmd":["sh"]}`
	var guestBody string
	handler := NewHandler(&fakeNativeRuntime{execFunc: func(context.Context, string, []string, io.Writer, io.Writer) (int, error) {
		t.Error("interactive exec must not run through wslc.exe")
		return 0, nil
	}}, fakeGuestClient(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/containers/container-id/exec" {
			t.Errorf("guest request path = %s, want the exec create route", request.URL.Path)
		}
		data, _ := io.ReadAll(request.Body)
		guestBody = string(data)
		return guestResponse(http.StatusCreated, `{"Id":"guest-exec"}`), nil
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/containers/container-id/exec", strings.NewReader(body)))
	if response.Code != http.StatusCreated || !strings.Contains(response.Body.String(), "guest-exec") {
		t.Fatalf("exec create returned %d %s, want the guest exec ID", response.Code, response.Body.String())
	}
	if guestBody != body {
		t.Fatalf("guest received body %q, want %q", guestBody, body)
	}
}

func TestGuestExecInspectAndResizeAreProxied(t *testing.T) {
	t.Parallel()

	var paths []string
	handler := NewHandler(&fakeNativeRuntime{}, fakeGuestClient(func(request *http.Request) (*http.Response, error) {
		paths = append(paths, request.URL.Path)
		return guestResponse(http.StatusOK, `{"ID":"guest-exec","Running":true}`), nil
	}))
	for _, request := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/exec/guest-exec/json", nil),
		httptest.NewRequest(http.MethodPost, "/exec/guest-exec/resize?h=24&w=80", nil),
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d, want the guest 200", request.Method, request.URL, response.Code)
		}
	}
	if strings.Join(paths, ",") != "/exec/guest-exec/json,/exec/guest-exec/resize" {
		t.Fatalf("guest paths = %v, want inspect and resize forwarded", paths)
	}
}

func TestGuestExecStartRelaysTheTerminalStreamBothWays(t *testing.T) {
	t.Parallel()

	const startBody = `{"Detach":false,"Tty":true}`
	guestSide, bridgeSide := net.Pipe()
	t.Cleanup(func() { _ = guestSide.Close() })
	handler := NewHandler(&fakeNativeRuntime{}, fakeGuestClient(func(request *http.Request) (*http.Response, error) {
		data, _ := io.ReadAll(request.Body)
		if request.URL.Path != "/v1.54/exec/guest-exec/start" || request.Header.Get("Upgrade") != "tcp" || string(data) != startBody {
			t.Errorf("guest request = %s %v %q, want an upgraded exec start with the original body", request.URL.Path, request.Header, data)
		}
		return &http.Response{
			StatusCode: http.StatusSwitchingProtocols,
			Header:     http.Header{"Content-Type": {"application/vnd.docker.raw-stream"}},
			Body:       bridgeSide,
		}, nil
	}))
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	request := "POST /v1.54/exec/guest-exec/start HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Type: application/json\r\nContent-Length: 27\r\n\r\n" + startBody
	if _, err := client.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)
	response, err := http.ReadResponse(reader, nil)
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("exec start response = %v, %v; want 101", response, err)
	}

	if _, err := client.Write([]byte("ls\n")); err != nil {
		t.Fatal(err)
	}
	stdin := make([]byte, 3)
	if _, err := io.ReadFull(guestSide, stdin); err != nil || string(stdin) != "ls\n" {
		t.Fatalf("guest read %q, %v; want keystrokes relayed", stdin, err)
	}
	go func() { _, _ = guestSide.Write([]byte("bin")) }()
	stdout := make([]byte, 3)
	if _, err := io.ReadFull(reader, stdout); err != nil || string(stdout) != "bin" {
		t.Fatalf("client read %q, %v; want terminal output relayed", stdout, err)
	}
}
