// 本文件验证部署环境变量的 R2 配置边界、Inspect 的 Range 魔数与大小校验，以及 ResolveMessages 的去重并发拉取、非图片消息透传与非法内容拦截行为。

package images

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/gif"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// TestValidateR2Config 覆盖全空（禁用）、合法完整配置、部分缺失以及字段格式非法四类边界。
func TestValidateR2Config(t *testing.T) {
	configured, err := ValidateR2Config(R2Config{})
	if err != nil || configured {
		t.Fatalf("empty config: got configured=%v err=%v", configured, err)
	}

	valid := R2Config{
		AccountID:       "0123456789abcdef0123456789abcdef",
		Bucket:          "example-images-bucket",
		AccessKeyID:     "exampleAccessKeyId123456",
		AccessKeySecret: "exampleSecretAccessKeyValue1234567890abcd",
	}
	configured, err = ValidateR2Config(valid)
	if err != nil || !configured {
		t.Fatalf("valid config: got configured=%v err=%v", configured, err)
	}

	partial := valid
	partial.AccessKeySecret = ""
	if _, err := ValidateR2Config(partial); err == nil {
		t.Fatal("partial config should fail validation")
	}

	badAccount := valid
	badAccount.AccountID = "not-32-hex"
	if _, err := ValidateR2Config(badAccount); err == nil {
		t.Fatal("invalid account id should fail validation")
	}
}

// testR2Store 构造指向本地测试服务的 R2 Store，用于验证真实 S3 客户端路径与魔数校验。
func testR2Store(t *testing.T, serverURL, bucket string) *Store {
	t.Helper()
	client := s3.NewFromConfig(aws.Config{
		Region:       "auto",
		Credentials:  credentials.NewStaticCredentialsProvider("test-key", "test-secret", ""),
		BaseEndpoint: aws.String(serverURL),
	}, func(o *s3.Options) { o.UsePathStyle = true })
	return &Store{r2Client: client, r2Bucket: bucket}
}

// encodeTestPNG 生成一张最小合法 PNG 字节用于校验魔数与 base64 替换。
func encodeTestPNG(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// encodeTestGIF 生成一张最小合法 GIF 字节用于区分多图编码结果。
func encodeTestGIF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := gif.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestResolveMessagesDeduplicatesAndConcurrentFetch 验证仅替换 image_url 中的 oss:// 引用、重复引用只拉一次、多图并发拉取且非图片消息原样保留。
func TestResolveMessagesDeduplicatesAndConcurrentFetch(t *testing.T) {
	pngBytes := encodeTestPNG(t)
	gifBytes := encodeTestGIF(t)

	var oneHits, twoHits atomic.Int32
	// 两条独立拉取同时抵达服务端才放行，确保 ResolveMessages 对多图是并发而非串行拉取。
	var arrived atomic.Int32
	bothArrived := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bucket/aether-chat/u/one.png":
			oneHits.Add(1)
			if arrived.Add(1) == 2 {
				close(bothArrived)
			}
			select {
			case <-bothArrived:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(pngBytes)
		case "/bucket/aether-chat/u/two.gif":
			twoHits.Add(1)
			if arrived.Add(1) == 2 {
				close(bothArrived)
			}
			select {
			case <-bothArrived:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gifBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	store := testR2Store(t, server.URL, "bucket")
	plainMsg := json.RawMessage(`{"role":"user","content":"plain text mentioning oss://bucket/aether-chat/u/ignored.png"}`)
	textBlockOnlyMsg := json.RawMessage(`{"role":"user","content":[{"type":"text","text":"ref oss://bucket/aether-chat/u/ignored.png"},{"type":"image_url","image_url":{"url":"https://example.com/skip.png"}}]}`)
	messages := []json.RawMessage{
		plainMsg,
		textBlockOnlyMsg,
		json.RawMessage(`{"role":"user","content":[{"type":"image_url","image_url":{"url":"oss://bucket/aether-chat/u/one.png"}},{"type":"text","text":"keep"},{"type":"image_url","image_url":{"url":"https://example.com/skip.png"}}]}`),
		json.RawMessage(`{"role":"tool","content":[{"type":"image_url","image_url":{"url":"oss://bucket/aether-chat/u/two.gif"}},{"type":"image_url","image_url":{"url":"oss://bucket/aether-chat/u/one.png"}}]}`),
	}

	resolved, err := store.ResolveMessages(t.Context(), messages)
	if err != nil {
		t.Fatalf("ResolveMessages failed: %v", err)
	}
	if oneHits.Load() != 1 || twoHits.Load() != 1 {
		t.Fatalf("expected 1 fetch per unique ref, got one=%d two=%d", oneHits.Load(), twoHits.Load())
	}
	if !bytes.Equal(resolved[0], plainMsg) {
		t.Fatalf("plain message mutated: %s", resolved[0])
	}
	if !bytes.Equal(resolved[1], textBlockOnlyMsg) {
		t.Fatalf("non-oss image message mutated: %s", resolved[1])
	}

	wantPNG := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
	wantGIF := "data:image/gif;base64," + base64.StdEncoding.EncodeToString(gifBytes)

	var msg2 struct {
		Content []struct {
			Type     string `json:"type"`
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(resolved[2], &msg2); err != nil {
		t.Fatal(err)
	}
	if msg2.Content[0].ImageURL.URL != wantPNG || msg2.Content[2].ImageURL.URL != "https://example.com/skip.png" {
		t.Fatalf("unexpected resolved msg2: %s", resolved[2])
	}

	var msg3 struct {
		Content []struct {
			ImageURL struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(resolved[3], &msg3); err != nil {
		t.Fatal(err)
	}
	if msg3.Content[0].ImageURL.URL != wantGIF || msg3.Content[1].ImageURL.URL != wantPNG {
		t.Fatalf("unexpected resolved msg3: %s", resolved[3])
	}
}

// TestResolveMessagesRejectsInvalidBytes 验证从 R2 读到的非图片字节会被魔数校验拦截并向上返回错误。
func TestResolveMessagesRejectsInvalidBytes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not an image"))
	}))
	defer server.Close()

	store := testR2Store(t, server.URL, "bucket")
	messages := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":[{"type":"image_url","image_url":{"url":"oss://bucket/aether-chat/u/fake.png"}}]}`),
	}
	if _, err := store.ResolveMessages(t.Context(), messages); err == nil {
		t.Fatal("expected magic-byte validation error for non-image payload")
	}
}

// TestInspectUsesRangeAndValidatesBounds 验证 Inspect 仅通过 Range 拉取前 512 字节，并正确校验 20 MiB 上限、魔数、空对象与异常 Content-Range。
func TestInspectUsesRangeAndValidatesBounds(t *testing.T) {
	pngBytes := encodeTestPNG(t)
	paddedHeader := make([]byte, 512)
	copy(paddedHeader, pngBytes)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Range"); got != "bytes=0-511" {
			t.Errorf("expected Range bytes=0-511, got %q", got)
			http.Error(w, "missing range", http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/bucket/aether-chat/u/small.png":
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(pngBytes)-1, len(pngBytes)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(pngBytes)
		case "/bucket/aether-chat/u/max.png":
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-511/%d", MaxImageBytes))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(paddedHeader)
		case "/bucket/aether-chat/u/too-large.png":
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-511/%d", MaxImageBytes+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(paddedHeader)
		case "/bucket/aether-chat/u/fake.png":
			w.Header().Set("Content-Range", "bytes 0-511/10485760")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write([]byte("not an image"))
		case "/bucket/aether-chat/u/empty.png":
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		case "/bucket/aether-chat/u/unknown-total.png":
			w.Header().Set("Content-Range", "bytes 0-511/*")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(paddedHeader)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	store := testR2Store(t, server.URL, "bucket")

	size, mime, err := store.Inspect(t.Context(), "oss://bucket/aether-chat/u/small.png")
	if err != nil || size != len(pngBytes) || mime != "image/png" {
		t.Fatalf("small.png: got size=%d mime=%q err=%v", size, mime, err)
	}

	size, mime, err = store.Inspect(t.Context(), "oss://bucket/aether-chat/u/max.png")
	if err != nil || size != MaxImageBytes || mime != "image/png" {
		t.Fatalf("max.png: got size=%d mime=%q err=%v", size, mime, err)
	}

	for _, ref := range []string{
		"oss://bucket/aether-chat/u/too-large.png",
		"oss://bucket/aether-chat/u/fake.png",
		"oss://bucket/aether-chat/u/empty.png",
		"oss://bucket/aether-chat/u/unknown-total.png",
	} {
		if _, _, err := store.Inspect(t.Context(), ref); err == nil {
			t.Fatalf("%s: expected Inspect to reject invalid image", ref)
		}
	}
}
