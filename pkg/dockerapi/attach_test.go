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
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const attachRequest = "POST /v1.54/containers/container-id/attach?stream=1&stdin=1&stdout=1 HTTP/1.1\r\nHost: docker\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: 0\r\n\r\n"

func TestAttachRelaysTheUpgradedGuestStreamBothWays(t *testing.T) {
	t.Parallel()

	guestSide, bridgeSide := net.Pipe()
	t.Cleanup(func() { _ = guestSide.Close() })
	handler := NewHandler(&fakeNativeRuntime{}, fakeGuestClient(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path != "/v1.54/containers/container-id/attach" || request.Header.Get("Upgrade") != "tcp" {
			t.Errorf("guest request = %s %v, want an upgraded attach", request.URL.Path, request.Header)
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
	if _, err := client.Write([]byte(attachRequest)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(client)
	response, err := http.ReadResponse(reader, nil)
	if err != nil || response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("attach response = %v, %v; want 101", response, err)
	}

	if _, err := client.Write([]byte("in")); err != nil {
		t.Fatal(err)
	}
	stdin := make([]byte, 2)
	if _, err := io.ReadFull(guestSide, stdin); err != nil || string(stdin) != "in" {
		t.Fatalf("guest read %q, %v; want stdin relayed", stdin, err)
	}
	go func() { _, _ = guestSide.Write([]byte("out")) }()
	stdout := make([]byte, 3)
	if _, err := io.ReadFull(reader, stdout); err != nil || string(stdout) != "out" {
		t.Fatalf("client read %q, %v; want output relayed", stdout, err)
	}
}

func TestAttachPassesGuestErrorsThrough(t *testing.T) {
	t.Parallel()

	handler := NewHandler(&fakeNativeRuntime{}, fakeGuestClient(func(*http.Request) (*http.Response, error) {
		return guestResponse(http.StatusNotFound, `{"message":"No such container: missing"}`), nil
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/containers/missing/attach?stream=1", nil))
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), "No such container") {
		t.Fatalf("attach returned %d %s, want the guest 404", response.Code, response.Body.String())
	}
}
