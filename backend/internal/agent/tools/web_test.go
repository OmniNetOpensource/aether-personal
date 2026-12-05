// 本文件验证联网客户端 postJSON 的错误提取逻辑：嵌套 error 对象、Serper 顶层 message、纯文本报错均能保留可读详情，且 200 响应中的顶层 message 不会被误判为错误。

package tools

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWebClientPostJSONErrorDetails(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		wantErr     bool
		wantContain string
	}{
		{
			name:        "serper top-level message on 400",
			status:      http.StatusBadRequest,
			body:        `{"message":"Query operator intext is not supported","statusCode":400}`,
			wantErr:     true,
			wantContain: "HTTP 400: Query operator intext is not supported",
		},
		{
			name:        "nested error object on 429",
			status:      http.StatusTooManyRequests,
			body:        `{"error":{"code":"rate_limit","message":"Too many requests","request_id":"req_1"}}`,
			wantErr:     true,
			wantContain: "HTTP 429: rate_limit Too many requests req_1",
		},
		{
			name:        "plain text body fallback on 502",
			status:      http.StatusBadGateway,
			body:        "upstream gateway timeout",
			wantErr:     true,
			wantContain: "HTTP 502: upstream gateway timeout",
		},
		{
			name:    "top-level message on 200 is not an error",
			status:  http.StatusOK,
			body:    `{"message":"ok","value":42}`,
			wantErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			client := webClient{httpClient: server.Client()}
			var decoded struct {
				Message string `json:"message"`
				Value   int    `json:"value"`
			}
			err := client.postJSON(context.Background(), server.URL, "X-API-KEY", "test", map[string]string{"q": "hello"}, &decoded)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				if !strings.Contains(err.Error(), tc.wantContain) {
					t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantContain)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if decoded.Value != 42 {
				t.Fatalf("decoded.Value = %d, want 42", decoded.Value)
			}
		})
	}
}
