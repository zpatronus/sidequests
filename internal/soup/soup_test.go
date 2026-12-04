package soup

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGroqRotationAndPairCooldown(t *testing.T) {
	keys := parseKeys(`[" key-a ", "key-b", "key-a"]`)
	if !reflect.DeepEqual(keys, []string{"key-a", "key-b"}) {
		t.Fatalf("unexpected key parsing: %v", keys)
	}
	now := time.Unix(0, 0)
	var calls []string
	rejectPrimary := true
	client := &http.Client{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		var input struct{ Model string }
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Fatal(err)
		}
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		calls = append(calls, key+":"+input.Model)
		if rejectPrimary && input.Model == models[0] {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		response := `{"choices":[{"message":{"content":"{\"verdict\":\"yes\",\"reply\":\"他们认识。\"}"}}]}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, nil
	})}
	g := &groq{keys: keys, endpoint: "https://example.test", client: client, now: func() time.Time { return now }, until: make(map[pair]time.Time)}
	for range 2 {
		if _, err := g.judge(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
	}
	now = now.Add(5 * time.Minute)
	rejectPrimary = false
	if _, err := g.judge(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	want := []string{"key-a:" + models[0], "key-b:" + models[0], "key-a:" + models[1], "key-b:" + models[1], "key-a:" + models[0]}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("attempt order = %v, want %v", calls, want)
	}
}

func TestQuestionLimitAndPrivateAnswer(t *testing.T) {
	s := &server{
		cipher: gameCipher("test-session-secret", nil), stories: []story{{"汤面测试", "保密汤底"}}, slots: make(chan struct{}, 1),
		judge: func(_ context.Context, messages []message) (ruling, error) {
			if !strings.Contains(messages[0].Content, "保密汤底") {
				t.Fatal("judge was not given the answer")
			}
			if len(messages) > 100 {
				t.Fatal("long transcript was not bounded")
			}
			if messages[len(messages)-1].Content == "完整推理" {
				return ruling{"solved"}, nil
			}
			if messages[len(messages)-1].Content == "是甲说的还是乙说的？" {
				if strings.HasPrefix(messages[0].Content, victoryPrompt) {
					return ruling{"partial"}, nil
				}
				return ruling{"solved"}, nil
			}
			return ruling{"unknown"}, nil
		},
	}
	app := s.handler()
	call := func(path, token, question string, code int) view {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"token": token, "question": question})
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(body)))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s: got %d (%s), want %d", path, w.Code, w.Body, code)
		}
		var result view
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	start := call("/api/start", "", "", 201)
	if start.Token == "" || start.Answer != "" || start.Limit != 100 {
		t.Fatalf("unexpected start: %+v", start)
	}
	unconfirmed := call("/api/chat", start.Token, "是甲说的还是乙说的？", 200)
	if unconfirmed.Outcome != "" || unconfirmed.Answer != "" || len(unconfirmed.History) != 2 ||
		unconfirmed.History[1].Content != verdictReplies["partial"] {
		t.Fatal("unconfirmed victory ended the game or revealed the answer")
	}
	solved := call("/api/chat", start.Token, "完整推理", 200)
	if solved.Outcome != "solved" || solved.Answer != "保密汤底" || len(solved.History) != 2 {
		t.Fatal("solved verdict did not reveal the answer on the same turn")
	}
	token := start.Token
	call("/api/game", token+"a", "", 404)
	for turn := 1; turn <= 100; turn++ {
		if turn == 50 {
			app = (&server{
				cipher: gameCipher("test-session-secret", nil), stories: s.stories,
				slots: make(chan struct{}, 1), judge: s.judge,
			}).handler()
		}
		v := call("/api/chat", token, "这个细节与故事有关吗？", 200)
		token = v.Token
		if len(v.History) != 2*turn {
			t.Fatalf("wrong history length at turn %d", turn)
		}
		if v.History[len(v.History)-1].Content != "根据现有故事无法确定。" {
			t.Fatal("host response did not use the fixed verdict text")
		}
		if turn < 100 && (v.Answer != "" || v.Outcome != "") {
			t.Fatal("game ended before the limit")
		}
		if turn == 100 && (v.Answer != "保密汤底" || v.Outcome != "limit") {
			t.Fatal("question limit did not reveal the answer")
		}
	}
}
