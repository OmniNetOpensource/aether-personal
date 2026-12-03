// 本文件验证记忆文件大小上限与拆分校验规则：新建超限拦截、已有超大文件拒增允许缩减，以及 80% 软提醒边界。

package memory

import (
	"strings"
	"testing"
)

// TestValidateFileSize 确认单文件 8,000 字符上限的各类边界行为。
func TestValidateFileSize(t *testing.T) {
	underWarn := strings.Repeat("记", warnMemoryFileCharacters-1)
	if errMsg, note := validateFileSize("/memories/topics/a.md", "", underWarn, true); errMsg != "" || note != "" {
		t.Fatalf("under warn: got err=%q note=%q, want both empty", errMsg, note)
	}

	atWarn := strings.Repeat("记", warnMemoryFileCharacters)
	if errMsg, note := validateFileSize("/memories/topics/a.md", "", atWarn, true); errMsg != "" || !strings.Contains(note, "6400/8000") {
		t.Fatalf("at warn: got err=%q note=%q", errMsg, note)
	}

	overLimit := strings.Repeat("记", maxMemoryFileCharacters+1)
	if errMsg, _ := validateFileSize("/memories/topics/a.md", "", overLimit, true); !strings.Contains(errMsg, "exceeding the 8000-character") {
		t.Fatalf("create over limit: got err=%q, want limit error", errMsg)
	}

	// 存量超大文件继续增长或持平必须拒绝。
	legacyLarge := strings.Repeat("记", maxMemoryFileCharacters+500)
	legacyLarger := strings.Repeat("记", maxMemoryFileCharacters+600)
	if errMsg, _ := validateFileSize("/memories/topics/personal-life.md", legacyLarge, legacyLarger, false); !strings.Contains(errMsg, "exceeding the 8000-character") {
		t.Fatalf("edit growing oversized file: got err=%q, want limit error", errMsg)
	}
	if errMsg, _ := validateFileSize("/memories/topics/personal-life.md", legacyLarge, legacyLarge, false); !strings.Contains(errMsg, "exceeding the 8000-character") {
		t.Fatalf("edit non-shrinking oversized file: got err=%q, want limit error", errMsg)
	}

	// 存量超大文件被缩减（即使仍高于上限）必须放行并附提醒，避免拆分卡死。
	legacyShrunk := strings.Repeat("记", maxMemoryFileCharacters+100)
	if errMsg, note := validateFileSize("/memories/topics/personal-life.md", legacyLarge, legacyShrunk, false); errMsg != "" || !strings.Contains(note, "continue splitting") {
		t.Fatalf("edit shrinking oversized file: got err=%q note=%q", errMsg, note)
	}
}
