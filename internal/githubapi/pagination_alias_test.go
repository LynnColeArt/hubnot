//go:build !nogithub && !noforge

package githubapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestPaginationNumericAliasRequiresSelectedRepositoryIdentity(t *testing.T) {
	for _, alias := range []string{"/repositories/42/issues", "/repositories/43/issues", "/repositories/42/pulls"} {
		t.Run(alias, func(t *testing.T) {
			pages, lookups := 0, 0
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/alice/project":
					lookups++
					fmt.Fprint(w, `{"id":42,"node_id":"R_42","full_name":"alice/project","created_at":"2026-01-01T00:00:00Z"}`)
				case "/repos/alice/project/issues":
					pages++
					if pages == 1 {
						w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?state=all&per_page=100&page=2>; rel="next"`, r.Host, alias))
					}
					json.NewEncoder(w).Encode([]Issue{fixtureIssue(pages)})
				default:
					t.Errorf("request escaped original endpoint: %s", r.URL)
					http.Error(w, "unexpected", 500)
				}
			}, "test-token")
			rows, err := c.ListIssues(context.Background(), "alice/project")
			if alias == "/repositories/42/issues" {
				if err != nil || len(rows) != 2 || pages != 2 || lookups != 1 {
					t.Fatalf("rows=%v pages=%d lookups=%d error=%v", rows, pages, lookups, err)
				}
			} else if err == nil || rows != nil || pages != 1 {
				t.Fatalf("accepted unrelated alias: %v %v", rows, err)
			}
		})
	}
}
