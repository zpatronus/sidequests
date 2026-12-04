package soup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var models = []string{"openai/gpt-oss-120b", "openai/gpt-oss-20b"}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ruling struct {
	Verdict string `json:"verdict"`
	Reply   string `json:"reply"`
}

type pair struct {
	key   int
	model string
}

type groq struct {
	keys     []string
	endpoint string
	client   *http.Client
	now      func() time.Time
	mu       sync.Mutex
	next     int
	until    map[pair]time.Time
}

func parseKeys(raw string) []string {
	raw = strings.TrimSpace(raw)
	var entries []string
	if strings.HasPrefix(raw, "[") {
		if json.Unmarshal([]byte(raw), &entries) != nil {
			return nil
		}
	} else {
		entries = strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '\n' })
	}
	var keys []string
	seen := make(map[string]bool)
	for _, entry := range entries {
		key := strings.TrimSpace(entry)
		if key != "" && !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
	}
	return keys
}

func (g *groq) judge(ctx context.Context, messages []message) (ruling, error) {
	if len(g.keys) == 0 {
		return ruling{}, errors.New("Groq keys unavailable")
	}
	g.mu.Lock()
	start := g.next
	g.next = (start + 1) % len(g.keys)
	g.mu.Unlock()
	for _, model := range models {
		for offset := range g.keys {
			if ctx.Err() != nil {
				return ruling{}, ctx.Err()
			}
			p := pair{key: (start + offset) % len(g.keys), model: model}
			g.mu.Lock()
			cooling := g.now().Before(g.until[p])
			g.mu.Unlock()
			if cooling {
				continue
			}
			result, err := g.attempt(ctx, p, messages)
			if err == nil {
				return result, nil
			}
			// The upstream attempt timeout counts as a failure. Client cancellation does not.
			if ctx.Err() != nil {
				return ruling{}, ctx.Err()
			}
			g.mu.Lock()
			g.until[p] = g.now().Add(5 * time.Minute)
			g.mu.Unlock()
		}
	}
	return ruling{}, errors.New("no Groq pair available")
}

func (g *groq) attempt(ctx context.Context, p pair, messages []message) (ruling, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	payload, err := json.Marshal(map[string]any{
		"model": p.model, "messages": messages, "temperature": 0.2, "reasoning_effort": "low",
		"max_completion_tokens": 900, "response_format": map[string]string{"type": "json_object"},
	})
	if err != nil {
		return ruling{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(payload))
	if err != nil {
		return ruling{}, err
	}
	req.Header.Set("Authorization", "Bearer "+g.keys[p.key])
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(req)
	if err != nil {
		return ruling{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ruling{}, errors.New("Groq rejected completion")
	}
	var response struct{ Choices []struct{ Message message } }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&response); err != nil || len(response.Choices) == 0 {
		return ruling{}, errors.New("invalid Groq completion")
	}
	var result ruling
	if err := json.Unmarshal([]byte(response.Choices[0].Message.Content), &result); err != nil {
		return ruling{}, err
	}
	result.Reply = strings.TrimSpace(result.Reply)
	switch result.Verdict {
	case "solved", "yes", "no", "irrelevant", "unknown", "rephrase":
	default:
		return ruling{}, errors.New("invalid verdict")
	}
	if result.Reply == "" || utf8.RuneCountInString(result.Reply) > 240 {
		return ruling{}, errors.New("invalid reply")
	}
	return result, nil
}
