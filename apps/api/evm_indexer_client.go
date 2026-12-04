package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// EvmIndexerClient bridges LightFun API to the standalone backend-first PostgreSQL EVM indexer
// over HTTP + a single persistent SSE subscription (zero polling!).
type EvmIndexerClient struct {
	baseURL string
	hub     *EventHub
	http    *http.Client

	mu       sync.RWMutex
	lastHead map[string]any
}

func NewEvmIndexerClient(baseURL string, hub *EventHub) *EvmIndexerClient {
	return &EvmIndexerClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		hub:     hub,
		http: &http.Client{
			Timeout: 8 * time.Second,
			Transport: &http.Transport{
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     60 * time.Second,
			},
		},
	}
}

func (c *EvmIndexerClient) Enabled() bool {
	return c != nil && c.baseURL != ""
}

// StartRelay subscribes to the standalone evm-indexer SSE stream and forwards live HEAD/TRADE/TOKENS
// frames straight into LightFun's EventHub so clients stay 100% real-time without polling.
func (c *EvmIndexerClient) StartRelay(ctx context.Context) {
	if !c.Enabled() {
		return
	}
	go func() {
		backoff := 2 * time.Second
		for {
			if ctx.Err() != nil {
				return
			}
			err := c.runStream(ctx)
			if err != nil && ctx.Err() == nil {
				log.Printf("[evm-relay] disconnected from %s (%v), retrying in %s", c.baseURL, err, backoff)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
				if backoff < 20*time.Second {
					backoff *= 2
				}
			}
		}
	}()
}

func (c *EvmIndexerClient) runStream(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/stream", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	streamHTTP := &http.Client{Timeout: 0}
	resp, err := streamHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return io.ErrUnexpectedEOF
	}
	log.Printf("[evm-relay] subscribed to %s/v1/stream", c.baseURL)

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		raw := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if raw == "" {
			continue
		}
		var env struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		if json.Unmarshal([]byte(raw), &env) != nil || env.Type == "" {
			continue
		}
		var payload any
		if json.Unmarshal(env.Data, &payload) != nil {
			continue
		}

		switch env.Type {
		case "HEAD":
			if m, ok := payload.(map[string]any); ok {
				c.mu.Lock()
				c.lastHead = m
				c.mu.Unlock()
			}
			c.hub.PublishTopic("evm", "EVM_HEAD", payload)
		case "TOKENS_SNAPSHOT":
			c.hub.PublishTopic("evm", "EVM_TOKENS", payload)
		case "TRADE":
			c.hub.PublishTopic("evm", "EVM_TRADE", payload)
			if m, ok := payload.(map[string]any); ok {
				if tok, ok := m["tokenAddress"].(string); ok && tok != "" {
					c.hub.PublishTopic("evm:"+strings.ToLower(tok), "EVM_TRADE", payload)
				}
			}
		}
	}
	return scanner.Err()
}

// ProxyGet transparently forwards a GET request to the standalone evm-indexer.
func (c *EvmIndexerClient) ProxyGet(w http.ResponseWriter, r *http.Request, path string) bool {
	if !c.Enabled() {
		return false
	}
	target := c.baseURL + path
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, target, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	return true
}

func (c *EvmIndexerClient) FetchHealth(ctx context.Context) (map[string]any, bool) {
	if !c.Enabled() {
		return nil, false
	}
	tctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, c.baseURL+"/v1/health", nil)
	if err != nil {
		return nil, false
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, false
	}
	return out, true
}

func escapePathSeg(s string) string {
	return url.PathEscape(strings.TrimSpace(s))
}
