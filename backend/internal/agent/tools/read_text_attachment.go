// 本文件实现常驻工具 read_text_attachment：免启动沙箱直接从私有 R2 读取用户上传的 UTF-8 纯文本附件，超长正文交由全局工具输出落盘机制按需分页检索。

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/OmniNetOpensource/aether-personal/backend/internal/database"
	"github.com/OmniNetOpensource/aether-personal/backend/internal/storage"
	"github.com/google/uuid"
)

// maxReadTextAttachmentBytes 是免沙箱直读纯文本附件的字节上限（5 MiB），避免把超大日志整块读入后端内存。
const maxReadTextAttachmentBytes = 5 << 20

// readTextAttachmentTool 登记 read_text_attachment：直接读取当前用户的 UTF-8 文本/代码/CSV 附件，免去云电脑冷启动。
var readTextAttachmentTool = Tool{
	Name:       "read_text_attachment",
	StatusText: "正在读取附件",
	Definition: functionDefinition(
		"read_text_attachment",
		"Read a user-attached UTF-8 plain text, Markdown, code, JSON, YAML, log, or CSV file (up to 5 MiB) directly from chat storage without starting the computer. Large text files spill automatically so you can search or paginate them with read_tool_output. Use launch_sandbox and sandbox_import_file for binary files (PDF, Office, audio, video, archives) or when you need to run code or edit the file.",
		toolParams{
			Properties: map[string]toolParam{
				"source": {
					Type:        "string",
					Description: "The attachment's oss:// storage URL shown in the chat message",
				},
			},
			Required: []string{"source"},
		},
	),
	OutsideTransaction: true,
	Execute: func(ctx context.Context, deps Dependencies, _ *database.Queries, userID uuid.UUID, arguments string) (string, error) {
		return readTextAttachment(ctx, deps, userID, json.RawMessage(arguments))
	},
}

// readTextAttachment 校验对象归属后从 R2 读取 UTF-8 纯文本内容；超限或非纯文本返回模型可读的引导错误，系统故障向上抛出。
func readTextAttachment(ctx context.Context, deps Dependencies, userID uuid.UUID, args json.RawMessage) (string, error) {
	var input struct {
		Source string `json:"source"`
	}
	if err := decodeArguments(args, &input); err != nil {
		return "Error: " + err.Error(), nil
	}
	source := strings.TrimSpace(input.Source)
	if !storage.OwnedFileReference(source, userID) {
		return "Error: source must be an oss:// file attachment reference belonging to this user", nil
	}
	size, text, isText, err := deps.Storage.ReadTextFile(ctx, source, maxReadTextAttachmentBytes)
	if err != nil {
		return "", err
	}
	if size > maxReadTextAttachmentBytes {
		return fmt.Sprintf("Error: attachment is %d bytes, exceeding the 5 MiB direct text read limit; call launch_sandbox and sandbox_import_file to inspect it on the computer", size), nil
	}
	if !isText {
		return "Error: attachment is not a UTF-8 text file (binary or PDF); call launch_sandbox and sandbox_import_file to inspect it on the computer", nil
	}
	return text, nil
}
