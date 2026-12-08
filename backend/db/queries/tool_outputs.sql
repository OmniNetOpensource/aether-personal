-- 本文件保存超长工具输出的完整原文与按用户隔离的按需点查，供请求后阶段落库折叠与 read_tool_output 检索使用。

-- name: InsertToolOutput :one
-- 在工具回执同一租约事务内写入超长工具输出的完整原文，返回生成的 UUID 供预览信封引用。
INSERT INTO tool_outputs (user_id, step_id, tool_call_id, tool_name, content)
VALUES ($1, $2, $3, $4, $5)
RETURNING id;

-- name: GetToolOutput :one
-- 按 ID 与当前用户点查一份已保存的工具输出原文；不匹配时不返回任何记录，防止跨用户探测。
SELECT id, tool_name, content, created_at
FROM tool_outputs
WHERE id = $1 AND user_id = $2;
