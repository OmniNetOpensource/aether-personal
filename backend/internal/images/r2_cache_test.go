// 本文件验证部署环境变量的 R2 配置边界。

package images

import (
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

