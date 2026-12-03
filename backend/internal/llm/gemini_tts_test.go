// 本文件验证 Gemini TTS 的 Markdown 清洗、长文切块不截断多字节字符，以及 PCM 转标准 WAV 头的字节布局。

package llm

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPrepareSpeechText(t *testing.T) {
	input := strings.Join([]string{
		"### 实现思路",
		"",
		"先看 **核心代码**，参考 [官方文档](https://ai.google.dev/docs) 和 https://example.com/a/b。",
		"",
		"```go",
		"fmt.Println(\"hello\")",
		"```",
		"",
		"| 字段 | 说明 |",
		"| --- | :---: |",
		"| `url` | 预签名链接 |",
		"",
		"![示意图](https://example.com/pic.png)",
	}, "\n")

	got := PrepareSpeechText(input)
	for _, unwanted := range []string{"###", "**", "```", "fmt.Println", "https://", "![", "| ---", "`"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("清洗结果仍残留 %q:\n%s", unwanted, got)
		}
	}
	for _, expected := range []string{"实现思路", "核心代码", "官方文档", "代码略。", "预签名链接"} {
		if !strings.Contains(got, expected) {
			t.Fatalf("清洗结果缺少预期内容 %q:\n%s", expected, got)
		}
	}

	if onlyCode := PrepareSpeechText("```go\npackage main\n```"); onlyCode != "" {
		t.Fatalf("纯代码块应返回空字符串，实际得到 %q", onlyCode)
	}
}

func TestSplitSpeechChunks(t *testing.T) {
	longSentence := strings.Repeat("这是第一句话。", 8) + strings.Repeat("这是第二句话！", 8)
	chunks := SplitSpeechChunks(longSentence, 30)
	if len(chunks) < 2 {
		t.Fatalf("长文本应拆为多段，实际段数 %d", len(chunks))
	}
	var rebuilt strings.Builder
	for _, chunk := range chunks {
		if !utf8.ValidString(chunk) {
			t.Fatalf("切块产生非法 UTF-8: %q", chunk)
		}
		if utf8.RuneCountInString(chunk) > 30 {
			t.Fatalf("单块超出 30 字符上限: %d (%q)", utf8.RuneCountInString(chunk), chunk)
		}
		rebuilt.WriteString(chunk)
	}
	if rebuilt.String() != longSentence {
		t.Fatalf("切块重拼后内容不一致")
	}
}

func TestEncodePCM16MonoWAV(t *testing.T) {
	pcm := []byte{1, 2, 3, 4, 5, 6}
	wav := EncodePCM16MonoWAV(pcm, 24000)
	if len(wav) != 44+len(pcm) {
		t.Fatalf("WAV 总长度期望 %d，实际 %d", 44+len(pcm), len(wav))
	}
	if string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" || string(wav[36:40]) != "data" {
		t.Fatalf("WAV 文件头魔数错误")
	}
	if rate := binary.LittleEndian.Uint32(wav[24:28]); rate != 24000 {
		t.Fatalf("采样率期望 24000，实际 %d", rate)
	}
	if dataSize := binary.LittleEndian.Uint32(wav[40:44]); dataSize != uint32(len(pcm)) {
		t.Fatalf("数据区长度期望 %d，实际 %d", len(pcm), dataSize)
	}
}
