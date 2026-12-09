package internal_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "demolark/"

var (
	forbiddenDomainImports = []string{
		"net/http",
		"database/sql",
		"github.com/gin-gonic/gin",
		"github.com/jackc/pgx",
		"github.com/redis/go-redis",
		"github.com/coder/websocket",
		"github.com/minio/minio-go",
	}

	forbiddenApplicationImports = []string{
		"net/http",
		"database/sql",
		"github.com/gin-gonic/gin",
		"github.com/jackc/pgx",
		"github.com/redis/go-redis",
		"github.com/coder/websocket",
		"github.com/minio/minio-go",
	}
)

// TestDDDLayerArchitecture enforces bounded-context and onion-layer boundaries via Go AST inspection.
func TestDDDLayerArchitecture(t *testing.T) {
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		rel := filepath.ToSlash(path)
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}

		parts := strings.Split(rel, "/")
		if len(parts) < 2 {
			return nil
		}
		ctxName := parts[0] // shared | platform | config | identity | messaging | collaboration
		layer := ""
		if len(parts) >= 3 {
			layer = parts[1] // domain | application | infrastructure | interfaces
		}

		for _, imp := range f.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import in %s: %v", rel, err)
			}

			// Rule 1: internal/shared must stay framework-free and context-free.
			if ctxName == "shared" {
				if strings.HasPrefix(impPath, modulePrefix+"internal/") && !strings.HasPrefix(impPath, modulePrefix+"internal/shared") {
					t.Errorf("[ARCH-SHARED] %s must not depend on business/platform package %q", rel, impPath)
				}
				for _, bad := range forbiddenDomainImports {
					if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
						t.Errorf("[ARCH-SHARED] %s must not import framework/driver %q", rel, impPath)
					}
				}
			}

			// Rule 2: domain layer must be pure (stdlib + internal/shared + same-context domain only).
			if isBoundedContext(ctxName) && layer == "domain" {
				for _, bad := range forbiddenDomainImports {
					if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
						t.Errorf("[ARCH-DOMAIN] %s must not import infrastructure/web package %q", rel, impPath)
					}
				}
				if strings.HasPrefix(impPath, modulePrefix+"internal/") {
					allowedOwnDomain := modulePrefix + "internal/" + ctxName + "/domain"
					allowedShared := modulePrefix + "internal/shared"
					if !(impPath == allowedShared || strings.HasPrefix(impPath, allowedShared+"/") ||
						impPath == allowedOwnDomain || strings.HasPrefix(impPath, allowedOwnDomain+"/")) {
						t.Errorf("[ARCH-DOMAIN] %s may only import stdlib, internal/shared, or own domain; forbidden import: %q", rel, impPath)
					}
				} else if strings.Contains(impPath, ".") {
					t.Errorf("[ARCH-DOMAIN] %s must not import third-party package %q directly (put behind internal/shared or domain port)", rel, impPath)
				}
			}

			// Rule 3: application layer must not depend on HTTP/DB/Redis drivers or infrastructure/interfaces.
			if isBoundedContext(ctxName) && layer == "application" {
				for _, bad := range forbiddenApplicationImports {
					if impPath == bad || strings.HasPrefix(impPath, bad+"/") {
						t.Errorf("[ARCH-APP] %s must not import web/driver package %q", rel, impPath)
					}
				}
				if strings.Contains(impPath, "/infrastructure") || strings.Contains(impPath, "/interfaces") ||
					strings.HasPrefix(impPath, modulePrefix+"internal/platform") {
					t.Errorf("[ARCH-APP] %s must not depend on infrastructure/interfaces/platform package %q", rel, impPath)
				}
			}

			// Rule 4: cross-context isolation — no context may import another context's infrastructure or interfaces.
			if isBoundedContext(ctxName) && strings.HasPrefix(impPath, modulePrefix+"internal/") {
				sub := strings.TrimPrefix(impPath, modulePrefix+"internal/")
				subParts := strings.Split(sub, "/")
				if len(subParts) >= 2 && isBoundedContext(subParts[0]) && subParts[0] != ctxName {
					if subParts[1] == "infrastructure" || subParts[1] == "interfaces" {
						t.Errorf("[ARCH-BOUNDARY] %s must not import foreign context layer %q", rel, impPath)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk internal dir: %v", err)
	}
}

func isBoundedContext(name string) bool {
	switch name {
	case "identity", "messaging", "collaboration":
		return true
	default:
		return false
	}
}
