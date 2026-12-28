package llm

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func countUsageEvents(events []Event) int {
	n := 0
	for _, e := range events {
		if e.Usage != nil {
			n++
		}
	}
	return n
}

func TestUsageWireMergeAndResult(t *testing.T) {
	u := &wireUsage{}
	u.merge(nil)
	if got := u.result(FormatChat); got != nil {
		t.Fatalf("empty usage reported %+v", got)
	}
	var nilU *wireUsage
	nilU.merge(&wireUsage{InputTokens: ptr(1)}) // nil receiver must be a no-op

	u.merge(&wireUsage{
		InputTokens:   ptr(10),
		OutputTokens:  ptr(5),
		CacheRead:     ptr(20),
		CacheCreation: ptr(3),
	})
	// Anthropic counts cache reads and writes outside input_tokens; Chat does not.
	if got := u.result(FormatAnthropic); got == nil || *got != (Usage{Input: 33, Output: 5, Total: 38}) {
		t.Fatalf("anthropic result %+v", got)
	}
	if got := u.result(FormatChat); got == nil || *got != (Usage{Input: 10, Output: 5, Total: 15}) {
		t.Fatalf("chat result %+v", got)
	}

	// Explicit zero replaces a previous count, an omitted field keeps it.
	u.merge(&wireUsage{PromptTokens: ptr(12), CompletionTokens: ptr(0), TotalTokens: ptr(12)})
	if u.InputTokens == nil || *u.InputTokens != 12 || u.OutputTokens == nil || *u.OutputTokens != 0 {
		t.Fatalf("merged pointers input=%v output=%v", u.InputTokens, u.OutputTokens)
	}
	u.merge(&wireUsage{CacheRead: ptr(0)})
	if u.CacheRead == nil || *u.CacheRead != 0 || u.CacheCreation == nil || *u.CacheCreation != 3 {
		t.Fatalf("explicit zero cache read or omitted cache creation lost: %+v", u)
	}
	if got := u.result(FormatChat); got == nil || *got != (Usage{Input: 12, Output: 0, Total: 12}) {
		t.Fatalf("after explicit zero merge: %+v", got)
	}

	for name, w := range map[string]*wireUsage{
		"negative input":        {InputTokens: ptr(-1), OutputTokens: ptr(5)},
		"negative output":       {InputTokens: ptr(5), OutputTokens: ptr(-1)},
		"total below sum":       {InputTokens: ptr(10), OutputTokens: ptr(5), TotalTokens: ptr(14)},
		"total above sum":       {InputTokens: ptr(10), OutputTokens: ptr(5), TotalTokens: ptr(16)},
		"zero total":            {InputTokens: ptr(0), OutputTokens: ptr(0), TotalTokens: ptr(0)},
		"partial without total": {InputTokens: ptr(10)},
		"input overflow":        {InputTokens: ptr(math.MaxInt), OutputTokens: ptr(1)},
	} {
		if got := w.result(FormatChat); got != nil {
			t.Errorf("%s: got %+v, want nil", name, got)
		}
	}
	if got := (&wireUsage{InputTokens: ptr(math.MaxInt), CacheRead: ptr(1), OutputTokens: ptr(1)}).result(FormatAnthropic); got != nil {
		t.Errorf("anthropic cache overflow: got %+v, want nil", got)
	}
	// A partial breakdown with a provider total is still reported.
	if got := (&wireUsage{InputTokens: ptr(10), TotalTokens: ptr(14)}).result(FormatChat); got == nil || *got != (Usage{Input: 10, Output: 0, Total: 14}) {
		t.Errorf("partial with total: %+v", got)
	}
}

func TestChatStreamUsageChunkAndOnce(t *testing.T) {
	t.Run("SSE final usage chunk", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":40,\"total_tokens\":120}}\n\n" +
			"data: [DONE]\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		})
		if err != nil || msg.Content != "hi" {
			t.Fatalf("msg %+v err %v", msg, err)
		}
		if countUsageEvents(events) != 1 {
			t.Fatalf("usage events = %d, want 1: %+v", countUsageEvents(events), events)
		}
		last := events[len(events)-1]
		if last.Usage == nil || *last.Usage != (Usage{Input: 80, Output: 40, Total: 120}) {
			t.Fatalf("last event %+v", last)
		}
		for _, e := range events[:len(events)-1] {
			if e.Usage != nil {
				t.Fatalf("early usage event: %+v", e)
			}
		}
	})

	t.Run("mid-stream error emits no usage", func(t *testing.T) {
		body := "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":40,\"total_tokens\":120}}\n\n" +
			"data: {\"error\":{\"message\":\"provider boom\"}}\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		if _, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		}); err == nil {
			t.Fatal("expected stream error")
		}
		if n := countUsageEvents(events); n != 0 {
			t.Fatalf("got %d usage events on error, want 0", n)
		}
	})

	t.Run("truncated stream emits no usage", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":40,\"total_tokens\":120}}\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		_, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		})
		if !errors.Is(err, ErrIncompleteResponse) {
			t.Fatalf("err = %v, want ErrIncompleteResponse", err)
		}
		if n := countUsageEvents(events); n != 0 {
			t.Fatalf("got %d usage events on incomplete stream, want 0", n)
		}
	})

	t.Run("oversize body emits no usage", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":40,\"total_tokens\":120}}\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m", MaxBytes: 40}
		var events []Event
		_, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		})
		if !errors.Is(err, ErrTooBig) {
			t.Fatalf("err = %v, want ErrTooBig", err)
		}
		if n := countUsageEvents(events); n != 0 {
			t.Fatalf("got %d usage events on oversize body, want 0", n)
		}
	})

	t.Run("invalid usage ignored without failing reply", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":80,\"completion_tokens\":40,\"total_tokens\":10}}\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		})
		if err != nil || msg.Content != "ok" {
			t.Fatalf("msg %+v err %v", msg, err)
		}
		if n := countUsageEvents(events); n != 0 {
			t.Fatalf("got %d usage events for invalid total, want 0", n)
		}
	})

	t.Run("JSON body", func(t *testing.T) {
		body := `{"choices":[{"message":{"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":11,"completion_tokens":7,"total_tokens":18}}`
		srv, _, _ := serve(t, body)
		c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		})
		if err != nil || msg.Content != "hello" {
			t.Fatalf("msg %+v err %v", msg, err)
		}
		if countUsageEvents(events) != 1 || events[len(events)-1].Usage == nil ||
			*events[len(events)-1].Usage != (Usage{Input: 11, Output: 7, Total: 18}) {
			t.Fatalf("events %+v", events)
		}
	})
}

func TestStreamIncludeUsageOnlyWithEmit(t *testing.T) {
	var (
		mu       sync.Mutex
		bodies   []map[string]any
		reject   bool
		reqCount int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mu.Lock()
		bodies = append(bodies, m)
		reqCount++
		so, hasSO := m["stream_options"].(map[string]any)
		rejectThis := reject && hasSO && so["include_usage"] == true
		mu.Unlock()
		if rejectThis {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"stream_options is not supported"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL, APIKey: "k", Model: "m"}
	req := Request{Messages: []Message{{Role: "user", Content: "ping"}}}
	var events []Event
	if _, err := c.Stream(t.Context(), req, func(e Event) { events = append(events, e) }); err != nil {
		t.Fatal(err)
	}
	if err := c.Test(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Stream(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	if len(bodies) != 3 {
		mu.Unlock()
		t.Fatalf("got %d requests, want 3", len(bodies))
	}
	so, ok := bodies[0]["stream_options"].(map[string]any)
	if !ok || so["include_usage"] != true {
		mu.Unlock()
		t.Fatalf("Stream with emit missing stream_options.include_usage: %+v", bodies[0])
	}
	for i := 1; i <= 2; i++ {
		if _, exists := bodies[i]["stream_options"]; exists {
			mu.Unlock()
			t.Fatalf("request %d (emit == nil) has stream_options: %+v", i, bodies[i])
		}
	}
	mu.Unlock()

	mu.Lock()
	reject = true
	before := reqCount
	mu.Unlock()
	events = nil
	_, err := c.Stream(t.Context(), req, func(e Event) { events = append(events, e) })
	var api *APIError
	if !errors.As(err, &api) || api.Status != http.StatusBadRequest {
		t.Fatalf("err = %v, want 400 APIError", err)
	}
	mu.Lock()
	after := reqCount
	mu.Unlock()
	if after-before != 1 {
		t.Fatalf("Stream sent %d requests on 400, want 1 (no silent retry)", after-before)
	}
	if n := countUsageEvents(events); n != 0 {
		t.Fatalf("got %d usage events on 400, want 0", n)
	}
}

func TestAnthropicUsageMerge(t *testing.T) {
	t.Run("SSE message_start and message_delta", func(t *testing.T) {
		body := "event: message_start\n" +
			"data: {\"type\":\"message_start\",\"message\":{\"role\":\"assistant\",\"content\":[],\"usage\":{\"input_tokens\":10,\"cache_read_input_tokens\":20,\"cache_creation_input_tokens\":5,\"output_tokens\":1}}}\n\n" +
			"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"hi\"}}\n\n" +
			"data: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":30}}\n\n" +
			"data: {\"type\":\"message_stop\"}\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		})
		if err != nil || msg.Content != "hi" {
			t.Fatalf("msg %+v err %v", msg, err)
		}
		if countUsageEvents(events) != 1 {
			t.Fatalf("usage events = %d, want 1: %+v", countUsageEvents(events), events)
		}
		u := events[len(events)-1].Usage
		// input = 10 input + 20 cache read + 5 cache creation = 35; total = 35 + 30 = 65.
		if u == nil || *u != (Usage{Input: 35, Output: 30, Total: 65}) {
			t.Fatalf("usage = %+v, want {35 30 65}", u)
		}
	})

	t.Run("JSON body", func(t *testing.T) {
		body := `{"type":"message","content":[{"type":"text","text":"hi"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"cache_read_input_tokens":20,"cache_creation_input_tokens":5,"output_tokens":30}}`
		srv, _, _ := serve(t, body)
		c := &Client{Format: FormatAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		msg, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		})
		if err != nil || msg.Content != "hi" {
			t.Fatalf("msg %+v err %v", msg, err)
		}
		if countUsageEvents(events) != 1 || events[len(events)-1].Usage == nil ||
			*events[len(events)-1].Usage != (Usage{Input: 35, Output: 30, Total: 65}) {
			t.Fatalf("events %+v", events)
		}
	})

	t.Run("non-Anthropic format does not add cache fields to input", func(t *testing.T) {
		body := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15,\"cache_read_input_tokens\":20,\"cache_creation_input_tokens\":5}}\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{Format: FormatChat, BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		if _, err := c.Stream(t.Context(), Request{Messages: []Message{{Role: "user", Content: "q"}}}, func(e Event) {
			events = append(events, e)
		}); err != nil {
			t.Fatal(err)
		}
		if countUsageEvents(events) != 1 || events[len(events)-1].Usage == nil ||
			*events[len(events)-1].Usage != (Usage{Input: 10, Output: 5, Total: 15}) {
			t.Fatalf("events %+v", events)
		}
	})
}

func TestResponsesUsageMergeAndJSON(t *testing.T) {
	req := Request{Messages: []Message{{Role: "user", Content: "q"}}}

	t.Run("SSE response.completed", func(t *testing.T) {
		body := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n" +
			"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"hi\"}]}],\"usage\":{\"input_tokens\":100,\"output_tokens\":20,\"total_tokens\":120}}}\n\n"
		srv, _, _ := serve(t, body)
		c := &Client{Format: FormatResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		msg, err := c.Stream(t.Context(), req, func(e Event) { events = append(events, e) })
		if err != nil || msg.Content != "hi" {
			t.Fatalf("msg %+v err %v", msg, err)
		}
		if countUsageEvents(events) != 1 || events[len(events)-1].Usage == nil ||
			*events[len(events)-1].Usage != (Usage{Input: 100, Output: 20, Total: 120}) {
			t.Fatalf("events %+v", events)
		}
	})

	t.Run("JSON completed body", func(t *testing.T) {
		body := `{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"hi"}]}],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}`
		srv, _, _ := serve(t, body)
		c := &Client{Format: FormatResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"}
		var events []Event
		msg, err := c.Stream(t.Context(), req, func(e Event) { events = append(events, e) })
		if err != nil || msg.Content != "hi" {
			t.Fatalf("msg %+v err %v", msg, err)
		}
		if countUsageEvents(events) != 1 || events[len(events)-1].Usage == nil ||
			*events[len(events)-1].Usage != (Usage{Input: 100, Output: 20, Total: 120}) {
			t.Fatalf("events %+v", events)
		}
	})

	usageFrag := `"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}`
	for name, tc := range map[string]struct {
		body string
		want error
	}{
		"SSE incomplete token limit": {
			body: "data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"max_output_tokens\"}," + usageFrag + "}}\n\n",
			want: ErrTokenLimit,
		},
		"SSE incomplete other reason": {
			body: "data: {\"type\":\"response.incomplete\",\"response\":{\"status\":\"incomplete\",\"incomplete_details\":{\"reason\":\"content_filter\"}," + usageFrag + "}}\n\n",
			want: ErrIncompleteResponse,
		},
		"SSE failed": {
			body: "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"message\":\"boom\"}," + usageFrag + "}}\n\n",
		},
		"JSON incomplete token limit": {
			body: `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],` + usageFrag + `}`,
			want: ErrTokenLimit,
		},
		"JSON incomplete other reason": {
			body: `{"status":"incomplete","incomplete_details":{"reason":"content_filter"},"output":[],` + usageFrag + `}`,
			want: ErrIncompleteResponse,
		},
		"JSON failed": {
			body: `{"status":"failed","error":{"message":"boom"},"output":[],` + usageFrag + `}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _, _ := serve(t, tc.body)
			c := &Client{Format: FormatResponses, BaseURL: srv.URL, APIKey: "k", Model: "m"}
			var events []Event
			_, err := c.Stream(t.Context(), req, func(e Event) { events = append(events, e) })
			if err == nil {
				t.Fatal("expected error for incomplete/failed response")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if n := countUsageEvents(events); n != 0 {
				t.Fatalf("got %d usage events, want 0 (err %v)", n, err)
			}
		})
	}
}
