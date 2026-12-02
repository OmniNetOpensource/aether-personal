// 本文件验证后端路由与 Cloudflare 边缘代理的契约一致：业务接口统一收口于 /api/*，其余根路径协议端点必须与 worker.js 双向对齐。

package httpapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestHandlerRoutesMatchCloudflareWorker 确保所有非 /admin、非 SPA 的后端路由要么归属 /api/*，要么已在 worker.js 登记对应方法。
func TestHandlerRoutesMatchCloudflareWorker(t *testing.T) {
	backendRoutes := parseHandlerRoutes(t, "handler.go")
	workerRoutes := parseWorkerProtocolRoutes(t, filepath.Join("..", "..", "..", "infra", "cloudflare", "worker.js"))

	if !backendRoutes["GET /api/messages/files"] {
		t.Fatal("handler.go 缺少 GET /api/messages/files 路由")
	}
	if !backendRoutes["/api/"] {
		t.Fatal("handler.go 缺少 /api/ 404 兜底路由")
	}

	spaRoutes := map[string]bool{
		"GET /":                true,
		"GET /memories":        true,
		"GET /oauth/authorize": true,
		"GET /s/{token}":       true,
	}

	for pattern := range backendRoutes {
		method, path, hasMethod := strings.Cut(pattern, " ")
		if !hasMethod {
			path = pattern
		}
		if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/admin/") || spaRoutes[pattern] {
			continue
		}
		allowed, ok := workerRoutes[path]
		if !ok || !slices.Contains(allowed, method) {
			t.Errorf("根路径路由 %q 未收口到 /api/*，也未在 infra/cloudflare/worker.js 的 protocolMethods 中放行", pattern)
		}
	}

	for path, methods := range workerRoutes {
		for _, method := range methods {
			pattern := method + " " + path
			if !backendRoutes[pattern] {
				t.Errorf("infra/cloudflare/worker.js 放行了 %q，但 handler.go 未注册该路由", pattern)
			}
		}
	}

	wranglerData, err := os.ReadFile(filepath.Join("..", "..", "..", "infra", "cloudflare", "wrangler.jsonc"))
	if err != nil {
		t.Fatalf("读取 wrangler.jsonc 失败: %v", err)
	}
	if !strings.Contains(string(wranglerData), `"/api/*"`) {
		t.Fatal("infra/cloudflare/wrangler.jsonc 的 run_worker_first 缺少 \"/api/*\"")
	}
}

// parseHandlerRoutes 从 handler.go 的 AST 提取全部 mux.Handle / mux.HandleFunc 注册的路由模式。
func parseHandlerRoutes(t *testing.T, filename string) map[string]bool {
	t.Helper()
	fileSet := token.NewFileSet()
	file, err := parser.ParseFile(fileSet, filename, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败: %v", filename, err)
	}
	routes := map[string]bool{}
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		pattern, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("解析路由字面量 %s 失败: %v", lit.Value, err)
		}
		routes[pattern] = true
		return true
	})
	return routes
}

// parseWorkerProtocolRoutes 从 worker.js 的 protocolMethods 映射中提取根路径及其允许的 HTTP 方法集合。
func parseWorkerProtocolRoutes(t *testing.T, filename string) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", filename, err)
	}
	blockRe := regexp.MustCompile(`(?s)const protocolMethods = new Map\(\[(.*?)\]\);`)
	block := blockRe.FindSubmatch(data)
	if len(block) < 2 {
		t.Fatalf("%s 中未找到 protocolMethods 定义", filename)
	}
	entryRe := regexp.MustCompile(`\[\s*'([^']+)'\s*,\s*'([^']+)'\s*\]`)
	matches := entryRe.FindAllSubmatch(block[1], -1)
	routes := make(map[string][]string, len(matches))
	for _, match := range matches {
		path := string(match[1])
		rawMethods := strings.Split(string(match[2]), ",")
		for _, method := range rawMethods {
			routes[path] = append(routes[path], strings.TrimSpace(method))
		}
	}
	return routes
}
