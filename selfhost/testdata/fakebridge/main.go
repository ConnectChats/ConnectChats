// A stand-in for a bridge program, for the supervisor's test: it serves the bridge API with one QR sign-in.
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
)

func main() {
	token := "Bearer " + os.Getenv("BRIDGE_TOKEN")
	mux := http.NewServeMux()
	send := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux.HandleFunc("GET /flows", func(w http.ResponseWriter, r *http.Request) {
		send(w, []map[string]any{{"id": "qr", "name": map[string]string{"key": "k", "text": "QR code"}}})
	})
	mux.HandleFunc("GET /accounts", func(w http.ResponseWriter, r *http.Request) { send(w, []any{}) })
	step := map[string]any{"id": "L1", "step": map[string]any{"type": "display_and_wait", "instructions": "Scan it",
		"display_and_wait": map[string]string{"type": "qr", "data": "fake-qr"}}}
	mux.HandleFunc("POST /logins", func(w http.ResponseWriter, r *http.Request) { send(w, step) })
	mux.HandleFunc("GET /logins/L1", func(w http.ResponseWriter, r *http.Request) { send(w, step) })
	fmt.Println("bridge ready")
	_ = http.ListenAndServe(os.Getenv("BRIDGE_LISTEN"), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}
