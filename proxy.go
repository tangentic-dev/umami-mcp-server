package main

import (
	"bytes"
	"crypto/subtle"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

var forwardedRequestHeaders = []string{
	"Content-Type", "Accept", "Mcp-Protocol-Version", "Mcp-Session-Id", "Last-Event-Id",
}

var forwardedResponseHeaders = []string{"Content-Type", "Cache-Control", "Mcp-Session-Id"}

type ProxyHandler struct {
	upstream    string
	apiKey      string
	accessToken string
	client      *http.Client
}

func NewProxyHandler(umamiURL, apiKey, accessToken string) *ProxyHandler {
	return &ProxyHandler{
		upstream:    strings.TrimSuffix(umamiURL, "/") + "/mcp",
		apiKey:      apiKey,
		accessToken: accessToken,
		client:      &http.Client{Timeout: 2 * time.Minute},
	}
}

func (p *ProxyHandler) authorized(r *http.Request) bool {
	token := r.URL.Query().Get("token")
	if token == "" {
		token = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(p.accessToken)) == 1
}

func (p *ProxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !p.authorized(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize+1))
	if err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	if len(body) > maxBodySize {
		http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, p.upstream, bytes.NewReader(body))
	if err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}
	for _, name := range forwardedRequestHeaders {
		if v := r.Header.Get(name); v != "" {
			req.Header.Set(name, v)
		}
	}
	req.Header.Set("Authorization", "Bearer "+p.apiKey)

	resp, err := p.client.Do(req)
	if err != nil {
		log.Printf("Umami MCP request failed: %v", err)
		http.Error(w, "Could not reach Umami", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	switch resp.StatusCode {
	case http.StatusUnauthorized:
		log.Printf("Umami rejected UMAMI_API_KEY (401 from %s)", p.upstream)
		http.Error(w, "Umami rejected the server's API key", http.StatusBadGateway)
		return
	case http.StatusNotFound:
		log.Printf("Umami has no MCP endpoint at %s: set MCP_ENABLED=1 on Umami 3.4 or later", p.upstream)
		http.Error(w, "Umami's MCP endpoint is not enabled", http.StatusBadGateway)
		return
	}

	for _, name := range forwardedResponseHeaders {
		if v := resp.Header.Get(name); v != "" {
			w.Header().Set(name, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	copyAndFlush(w, resp.Body)
}

func copyAndFlush(w http.ResponseWriter, src io.Reader) {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
