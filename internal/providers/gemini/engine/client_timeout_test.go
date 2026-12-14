package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
	"time"
)

// 引擎是嵌进 unified2api 的进程内组件：一个坏的面板配置（impersonation 拼错、超时非法）
// 不能通过 os.Exit 把整个网关进程带走。这里把约束钉成静态断言，新文件也不会漏。
func TestEngineNeverExitsTheHostProcess(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read engine dir: %v", err)
	}
	scanned := 0
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		scanned++
		// Walk the AST instead of grepping: db.go documents os.Exit in comments to explain
		// why it panics instead, and a substring scan would fail on that documentation.
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if ok && pkg.Name == "os" && sel.Sel.Name == "Exit" {
				t.Errorf("%s: os.Exit(...) at %s — the engine runs inside unified2api and must never kill the host process",
					name, fset.Position(call.Pos()))
			}
			return true
		})
	}
	if scanned < 20 {
		t.Fatalf("scanned only %d engine files; the guard is not covering the package", scanned)
	}
}

// 面板改 request_timeout_sec 要立刻作用到新请求：缓存的客户端不能沿用旧超时。
func TestClientCacheFollowsTimeout(t *testing.T) {
	rtMu.Lock()
	saved := rtVal
	rtVal.RequestTimeout = 20
	rtMu.Unlock()
	defer func() { rtMu.Lock(); rtVal = saved; rtMu.Unlock() }()

	const proxy = "http://127.0.0.1:1"
	if got := getStdlibClient(proxy).Timeout; got != 20*time.Second {
		t.Fatalf("timeout = %v, want 20s", got)
	}
	rtMu.Lock()
	rtVal.RequestTimeout = 180
	rtMu.Unlock()
	if got := getStdlibClient(proxy).Timeout; got != 180*time.Second {
		t.Fatalf("after change timeout = %v, want 180s", got)
	}
	if getTLSClient() == nil {
		t.Fatal("tls client nil")
	}
}
