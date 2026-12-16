package executionlease

import (
	"net/http"
	"testing"
)

func TestTaskSupplementRouteScope(t *testing.T) {
	for _, tt := range []struct {
		method string
		path   string
		want   bool
	}{
		{http.MethodPost, "/api/daemon/tasks/task/supplements/claim", true},
		{http.MethodPost, "/api/daemon/tasks/task/supplements/comment/ack", true},
		{http.MethodGet, "/api/daemon/tasks/task/supplements/claim", false},
		{http.MethodDelete, "/api/daemon/tasks/task/supplements/comment/ack", false},
		{http.MethodPost, "/api/daemon/tasks/claim", false},
		{http.MethodPost, "/api/daemon/tasks/task/unrelated/claim", false},
		{http.MethodPost, "/api/daemon/tasks/task/unrelated/comment/ack", false},
		{http.MethodPost, "/api/daemon/tasks/task/supplements//ack", false},
		{http.MethodPost, "/api/daemon/tasks/task/supplements/comment/ack/extra", false},
		{http.MethodPost, "/api/daemon/tasks/task/supplements/claim/", false},
		{http.MethodPost, "/api/daemon/tasks//supplements/claim", false},
		{http.MethodPost, "/api/daemon/runtimes/runtime/tasks/task/supplements/claim", false},
	} {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			if got := IsTaskSupplementRoute(tt.method, tt.path); got != tt.want {
				t.Fatalf("route allowed=%v, want %v", got, tt.want)
			}
		})
	}
}
