package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newProxyTest(t *testing.T, upstream http.HandlerFunc) *ProxyHandler {
	t.Helper()
	srv := httptest.NewServer(upstream)
	t.Cleanup(srv.Close)
	return NewProxyHandler(srv.URL+"/", "umami_testkey", "secret")
}

func TestProxy_ForwardsWithAPIKey(t *testing.T) {
	var gotAuth, gotPath, gotBody, gotVersion string
	proxy := newProxyTest(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.String()
		gotVersion = r.Header.Get("Mcp-Protocol-Version")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	})

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	req := httptest.NewRequest(http.MethodPost, "/mcp?token=secret", strings.NewReader(body))
	req.Header.Set("Mcp-Protocol-Version", "2025-06-18")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if gotAuth != "Bearer umami_testkey" {
		t.Errorf("upstream Authorization = %q", gotAuth)
	}
	if gotPath != "/mcp" {
		t.Errorf("upstream path = %q, want /mcp with no token", gotPath)
	}
	if gotBody != body {
		t.Errorf("upstream body = %q", gotBody)
	}
	if gotVersion != "2025-06-18" {
		t.Errorf("upstream Mcp-Protocol-Version = %q", gotVersion)
	}
	if w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type = %q", w.Header().Get("Content-Type"))
	}
	if !strings.Contains(w.Body.String(), `"result"`) {
		t.Errorf("body = %s", w.Body.String())
	}
}

func TestProxy_AcceptsBearerAccessToken(t *testing.T) {
	proxy := newProxyTest(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status %d, want 202", w.Code)
	}
}

func TestProxy_RejectsMissingOrWrongToken(t *testing.T) {
	called := false
	proxy := newProxyTest(t, func(_ http.ResponseWriter, _ *http.Request) { called = true })

	for _, target := range []string{"/mcp", "/mcp?token=wrong"} {
		w := httptest.NewRecorder()
		proxy.ServeHTTP(w, httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{}`)))
		if w.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", target, w.Code)
		}
		if w.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("%s: should not ask the client to sign in", target)
		}
	}
	if called {
		t.Error("upstream was called without a valid token")
	}
}

func TestProxy_UpstreamAuthAndMissingEndpoint(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusNotFound} {
		proxy := newProxyTest(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="Umami MCP"`)
			w.WriteHeader(status)
		})
		w := httptest.NewRecorder()
		proxy.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/mcp?token=secret", strings.NewReader(`{}`)))
		if w.Code != http.StatusBadGateway {
			t.Errorf("upstream %d: status %d, want 502", status, w.Code)
		}
		if w.Header().Get("WWW-Authenticate") != "" {
			t.Errorf("upstream %d: WWW-Authenticate leaked to the client", status)
		}
	}
}

func TestProxy_StreamsEventStream(t *testing.T) {
	proxy := newProxyTest(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{}}\n\n")
	})
	w := httptest.NewRecorder()
	proxy.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/mcp?token=secret", strings.NewReader(`{}`)))
	if w.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("Content-Type = %q", w.Header().Get("Content-Type"))
	}
	if !strings.Contains(w.Body.String(), "data: ") {
		t.Errorf("body = %q", w.Body.String())
	}
	if !w.Flushed {
		t.Error("event stream was not flushed")
	}
}
