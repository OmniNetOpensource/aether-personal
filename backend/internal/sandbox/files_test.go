// 本文件验证沙箱 /mnt/workspace 路径校验与 aiod /v2/fs/* 文件接口的鉴权、流式上传（含中断无泄漏）和下载错误分类。

package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestCleanWorkspacePath 确认工作区路径必须严格位于 /mnt/workspace 子路径下，拒绝根目录、相对路径与目录穿越。
func TestCleanWorkspacePath(t *testing.T) {
	got, err := cleanWorkspacePath("/mnt/workspace/sub/../report.pdf")
	if err != nil || got != "/mnt/workspace/report.pdf" {
		t.Fatalf("cleanWorkspacePath valid = (%q, %v)", got, err)
	}
	for _, bad := range []string{"", "report.pdf", "/mnt/workspace", "/mnt/workspace/", "/mnt/workspace/../etc/passwd", "/tmp/a.pdf"} {
		if _, err := cleanWorkspacePath(bad); err == nil {
			t.Fatalf("expected error for invalid workspace path %q", bad)
		}
	}
}

// TestAIOMakeDir 确认建目录请求走 POST /v2/fs/mkdir、携带双令牌并传 parents=true。
func TestAIOMakeDir(t *testing.T) {
	var seenMethod, seenPath, seenAuth, seenTraffic string
	var body struct {
		Path    string `json:"path"`
		Parents bool   `json:"parents"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMethod = r.Method
		seenPath = r.URL.Path
		seenAuth = r.Header.Get("Authorization")
		seenTraffic = r.Header.Get("e2b-traffic-access-token")
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := aioFileClient("aio-tok", "fc-traffic")
	if err := aioMakeDir(context.Background(), client, server.URL, "/mnt/workspace/pdf_edit"); err != nil {
		t.Fatalf("aioMakeDir error = %v", err)
	}
	if seenMethod != http.MethodPost || seenPath != "/v2/fs/mkdir" {
		t.Fatalf("unexpected request %s %s", seenMethod, seenPath)
	}
	if seenAuth != "Bearer aio-tok" || seenTraffic != "fc-traffic" {
		t.Fatalf("unexpected auth headers: %q / %q", seenAuth, seenTraffic)
	}
	if body.Path != "/mnt/workspace/pdf_edit" || !body.Parents {
		t.Fatalf("unexpected mkdir body: %+v", body)
	}
}

// TestAIOUploadStreamSuccess 确认流式上传按 path 在前、file 在后的 multipart 顺序完整发送字节并携带双令牌。
func TestAIOUploadStreamSuccess(t *testing.T) {
	wantBytes := bytes.Repeat([]byte("PDF-BINARY-CHUNK-"), 4096)
	var fieldOrder []string
	var gotPath, gotFilename string
	var gotBytes []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v2/fs/upload" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok-1" || r.Header.Get("e2b-traffic-access-token") != "tr-1" {
			t.Errorf("missing auth headers")
		}
		mr, err := r.MultipartReader()
		if err != nil {
			t.Errorf("MultipartReader: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Errorf("NextPart: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fieldOrder = append(fieldOrder, part.FormName())
			data, _ := io.ReadAll(part)
			switch part.FormName() {
			case "path":
				gotPath = string(data)
			case "file":
				gotFilename = part.FileName()
				gotBytes = data
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := aioFileClient("tok-1", "tr-1")
	if err := aioUploadStream(context.Background(), client, server.URL, "/mnt/workspace/pdf/input.pdf", bytes.NewReader(wantBytes)); err != nil {
		t.Fatalf("aioUploadStream error = %v", err)
	}
	if strings.Join(fieldOrder, ",") != "path,file" {
		t.Fatalf("multipart field order = %v, want [path file]", fieldOrder)
	}
	if gotPath != "/mnt/workspace/pdf/input.pdf" || gotFilename != "input.pdf" {
		t.Fatalf("got path=%q filename=%q", gotPath, gotFilename)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("uploaded bytes mismatch: got %d bytes, want %d bytes", len(gotBytes), len(wantBytes))
	}
}

// failingReader 模拟上游 R2 读到一半网络中断，用于验证 io.Pipe 会立刻通过 CloseWithError 中止上传。
type failingReader struct {
	sent bool
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, "partial-data")
		return n, nil
	}
	return 0, r.err
}

// endlessReader 不断吐出数据，用于验证当服务端提前返回 4xx 时关闭管道读端能够唤醒并结束生产者协程而不死锁。
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'A'
	}
	return len(p), nil
}

// TestAIOUploadStreamAbortsCleanly 覆盖上游读流失败与服务端提前拒收两种异常路径，确保不静默截断且无协程卡死。
func TestAIOUploadStreamAbortsCleanly(t *testing.T) {
	t.Run("upstream read failure", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
		}))
		defer server.Close()

		sentinel := errors.New("r2 stream reset")
		err := aioUploadStream(context.Background(), aioFileClient("t", "tr"), server.URL, "/mnt/workspace/a.bin", &failingReader{err: sentinel})
		if !errors.Is(err, sentinel) {
			t.Fatalf("expected error wrapping %v, got %v", sentinel, err)
		}
	})

	t.Run("server rejects early without draining body", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"message":"destination directory not found"}`))
		}))
		defer server.Close()

		err := aioUploadStream(context.Background(), aioFileClient("t", "tr"), server.URL, "/mnt/workspace/missing/a.bin", endlessReader{})
		if err == nil {
			t.Fatal("expected error when server rejects upload early")
		}
	})
}

// TestAIODownloadStream 确认下载接口对 200 流、4xx 工具错误与 5xx 系统错误的分类处理正确。
func TestAIODownloadStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v2/fs/download" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok-2" || r.Header.Get("e2b-traffic-access-token") != "tr-2" {
			t.Errorf("missing auth headers")
		}
		switch r.URL.Query().Get("path") {
		case "/mnt/workspace/ok.txt":
			w.Header().Set("Content-Length", "11")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("hello world"))
		case "/mnt/workspace/missing.txt":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"file not found"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"io failed"}`))
		}
	}))
	defer server.Close()

	client := aioFileClient("tok-2", "tr-2")

	stream, size, toolErr, err := aioDownloadStream(context.Background(), client, server.URL, "/mnt/workspace/ok.txt")
	if err != nil || toolErr != "" || size != 11 {
		t.Fatalf("200 download got size=%d toolErr=%q err=%v", size, toolErr, err)
	}
	data, _ := io.ReadAll(stream)
	_ = stream.Close()
	if string(data) != "hello world" {
		t.Fatalf("body = %q, want %q", string(data), "hello world")
	}

	stream, _, toolErr, err = aioDownloadStream(context.Background(), client, server.URL, "/mnt/workspace/missing.txt")
	if err != nil || stream != nil || !strings.Contains(toolErr, "file not found") {
		t.Fatalf("404 download got stream=%v toolErr=%q err=%v", stream, toolErr, err)
	}

	stream, _, toolErr, err = aioDownloadStream(context.Background(), client, server.URL, "/mnt/workspace/boom.txt")
	if err == nil || stream != nil || toolErr != "" || !strings.Contains(err.Error(), "io failed") {
		t.Fatalf("500 download got stream=%v toolErr=%q err=%v", stream, toolErr, err)
	}
}
