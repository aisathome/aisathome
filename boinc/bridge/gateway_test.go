// SPDX-License-Identifier: Apache-2.0
package bridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// An answer with a password in it goes only where it was sent: the client follows no redirect.
func TestGatewayFollowsNoRedirect(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere.Add(1)
	}))
	defer other.Close()
	for _, code := range []int{http.StatusMovedPermanently, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+r.URL.Path, code)
		}))
		err := NewGateway(gw.URL, "boinc", "k").Answer(context.Background(), "r-0123456789abcdef",
			Answer{OK: true, Password: "a-password-here"})
		gw.Close()
		if statusOf(err) != code {
			t.Errorf("%d: err = %v, want the redirect as an APIError", code, err)
		}
	}
	if n := elsewhere.Load(); n != 0 {
		t.Fatalf("the redirect target got %d requests", n)
	}
}
