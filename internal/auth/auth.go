package auth

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

func Middleware(expectedToken string, next http.Handler) http.Handler {
	want := []byte(expectedToken)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "Bearer "
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, prefix) {
			http.Error(w, `{"error":"forbidden"}`, http.StatusUnauthorized)
			return
		}

		got := []byte(strings.TrimPrefix(header, prefix))
		if len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}
