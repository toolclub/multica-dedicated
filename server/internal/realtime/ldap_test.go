package realtime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestLDAPRealtimeRechecksExistingConnection(t *testing.T) {
	hub := NewHub()
	var revoked atomic.Bool
	hub.AuthorizeCredential = func(context.Context, string, string) error {
		if revoked.Load() {
			return errors.New("LDAP revoked")
		}
		return nil
	}
	go hub.Run()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		HandleWebSocket(hub, &mockMembershipChecker{}, nil, nil, w, r)
	}))
	defer server.Close()
	conn := connectWS(t, server)
	defer conn.Close()
	revoked.Store(true)
	_ = conn.SetReadDeadline(time.Now().Add(7 * time.Second))
	_, _, err := conn.ReadMessage()
	if err == nil {
		t.Fatal("revoked socket remained open")
	}
	if e, ok := err.(interface{ Timeout() bool }); ok && e.Timeout() {
		t.Fatal("socket closed only at client timeout")
	}
}
