package handlers

import (
	"errors"
	"net/http"
	"runtime/debug"
	"slices"

	"dorker/internal/logger"

	"github.com/gorilla/mux"
)

// RecoveryMiddleware catches handler panics, logs stack traces, and writes a safe 500 JSON error.
func RecoveryMiddleware(logger logger.Logger) mux.MiddlewareFunc {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if recovered := recover(); recovered != nil {
					if recErr, ok := recovered.(error); ok && errors.Is(recErr, http.ErrAbortHandler) {
						panic(recovered)
					}

					if logger != nil {
						logger.Error(
							"panic recovered",
							"error", recovered,
							"stack", string(debug.Stack()),
							"method", r.Method,
							"path", r.URL.Path,
						)
					}

					WriteErrorResponse(w, http.StatusInternalServerError, detailRequestFailed)
				}
			}()

			next.ServeHTTP(w, r)
		})
	}
}

// CORSMiddleware attaches configured CORS headers and short-circuits valid OPTIONS preflight requests.
func CORSMiddleware(allowedOrigins []string) mux.MiddlewareFunc {
	origins := allowedOrigins
	if len(origins) == 0 {
		origins = []string{"http://localhost:5173", "http://127.0.0.1:5173"}
	}

	allowAll := slices.Contains(origins, "*")

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" && (allowAll || slices.Contains(origins, origin)) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type")

				if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
					w.WriteHeader(http.StatusNoContent)

					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}
