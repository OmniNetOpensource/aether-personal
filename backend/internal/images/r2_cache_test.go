// 本文件验证部署环境变量的 R2 配置边界，以及上下文压缩后提取待清理 oss:// 图片引用的去重与过滤规则。

package images

import (
	"encoding/json"
	"slices"
	"testing"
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

// TestExtractImageReferences 验证仅提取 image_url 中的 oss:// 引用并去重，不误提普通文本或外部 HTTPS 图片。
func TestExtractImageReferences(t *testing.T) {
	messages := []json.RawMessage{
		json.RawMessage(`{"role":"user","content":"plain text mentioning oss://bucket/aether-chat/u/ignored.png"}`),
		json.RawMessage(`{"role":"user","content":[{"type":"image_url","image_url":{"url":"oss://bucket/aether-chat/u/one.png"}},{"type":"text","text":"[Attached image: source: oss://bucket/aether-chat/u/one.png]"},{"type":"image_url","image_url":{"url":"https://example.com/skip.png"}}]}`),
		json.RawMessage(`{"role":"tool","content":[{"type":"text","text":"fetched"},{"type":"image_url","image_url":{"url":"oss://bucket/aether-chat/u/two.jpg"}},{"type":"image_url","image_url":{"url":"oss://bucket/aether-chat/u/one.png"}}]}`),
	}
	got := ExtractImageReferences(messages)
	want := []string{
		"oss://bucket/aether-chat/u/one.png",
		"oss://bucket/aether-chat/u/two.jpg",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ExtractImageReferences = %v, want %v", got, want)
	}
}
