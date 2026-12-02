// 本文件验证 R2 浏览器直传的签名约束与前端请求头契约。

package images

import (
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"net/url"
	"strings"
	"testing"
)

// TestPresignedBrowserUpload 使用本地签名验证大小、类型和禁止覆盖条件。
func TestPresignedBrowserUpload(t *testing.T) {
	client := s3.NewFromConfig(aws.Config{Region: "auto", Credentials: credentials.NewStaticCredentialsProvider("example", "test", ""), BaseEndpoint: aws.String("https://example.r2.cloudflarestorage.com")}, func(o *s3.Options) { o.UsePathStyle = true })
	raw, headers, err := presignPutObject(t.Context(), client, "bucket", "key", "image/png", 42)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	signed := ";" + u.Query().Get("X-Amz-SignedHeaders") + ";"
	for _, name := range []string{"content-length", "content-type", "cache-control", "if-none-match", "host"} {
		if !strings.Contains(signed, ";"+name+";") {
			t.Errorf("missing %s in %s", name, signed)
		}
	}
	if headers["If-None-Match"] != "*" || headers["Content-Type"] != "image/png" || headers["Cache-Control"] != privateCacheControl || len(headers) != 3 {
		t.Errorf("browser headers %v", headers)
	}
}

// TestDownloadImageURL 验证图片下载链接带有 RFC 5987 attachment 文件名响应参数，且仅接受当前 Bucket 的内部对象。
func TestDownloadImageURL(t *testing.T) {
	client := s3.NewFromConfig(aws.Config{Region: "auto", Credentials: credentials.NewStaticCredentialsProvider("example", "test", ""), BaseEndpoint: aws.String("https://example.r2.cloudflarestorage.com")}, func(o *s3.Options) { o.UsePathStyle = true })
	store := &Store{r2Client: client, r2Bucket: "bucket"}

	raw, err := store.DownloadImageURL(t.Context(), "oss://bucket/aether-chat/u1/pic.png", "设计稿 01.png")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	disposition := u.Query().Get("response-content-disposition")
	if !strings.HasPrefix(disposition, "attachment; filename*=UTF-8''") || !strings.Contains(disposition, ".png") {
		t.Errorf("unexpected response-content-disposition: %q", disposition)
	}
	if _, err := store.DownloadImageURL(t.Context(), "oss://other-bucket/aether-chat/u1/pic.png", "pic.png"); err == nil {
		t.Error("expected cross-bucket reference to fail")
	}
}
