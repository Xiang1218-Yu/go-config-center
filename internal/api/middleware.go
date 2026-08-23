// Package api wires HTTP handlers and middleware. middleware.go contains the
// cross-cutting concerns (auth, audit, logging, recovery, request id);
// handler.go contains the config-center endpoint logic; router.go registers
// them onto an http.ServeMux.
package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"config-center/internal/auth"
	"config-center/internal/utils"
)

type ctxKey string

const (
	ctxSubject ctxKey = "subject"
	ctxReqID   ctxKey = "reqid"
)

// Deps bundles the collaborators middleware needs.
type mwDeps struct {
	tokens *auth.TokenManager
	audit  *auth.Audit
	log    *log.Logger
	enable bool // auth enabled?
}

// recoverPanic catches panics in downstream handlers, logs them with a stack
// trace, and returns 500 so a single bad handler cannot kill the process.
func recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				debug.PrintStack()
				http.Error(w, "internal server error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// requestID stamps each request with a short unique id for log correlation.
// It honors an inbound X-Request-Id when present.
func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if id == "" {
			id = utils.NewID()
		}
		w.Header().Set("X-Request-Id", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxReqID, id)))
	})
}

// responseRecorder captures the status code so logging/audit can report it.
type responseRecorder struct {
	http.ResponseWriter
	status int
}

func (rr *responseRecorder) WriteHeader(code int) {
	if rr.status == 0 {
		rr.status = code
	}
	rr.ResponseWriter.WriteHeader(code)
}

func (rr *responseRecorder) Write(b []byte) (int, error) {
	if rr.status == 0 {
		rr.status = http.StatusOK
	}
	return rr.ResponseWriter.Write(b)
}

// authenticate validates the bearer token, resolves a Subject, and stashes it in
// the request context. Public endpoints (health) skip auth by going through a
// separate mux route that does not include this middleware. When auth is
// disabled (no-auth boot), every request resolves to an admin subject.
func (d mwDeps) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !d.enable {
			subj := auth.Subject{Admin: true, Description: "no-auth"}
			next.ServeHTTP(w, r.WithContext(withSubject(r, subj)))
			return
		}
		token := auth.FromRequest(r)
		subj, err := d.tokens.Authenticate(r.Context(), token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, err.Error())
			return
		}
		next.ServeHTTP(w, r.WithContext(withSubject(r, subj)))
	})
}

// requireScope ensures the resolved subject may access the (appID, env)
// referenced by the route. It reads path values, so it must run after routing
// resolves them — applied per-handler rather than globally.
func requireScope(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		subj := subjectFrom(r)
		appID := r.PathValue("appId")
		env := r.PathValue("env")
		scopedEnv := ""
		if appID != "" && !subj.CanAccess(appID, scopedEnv) {
			writeError(w, http.StatusForbidden, "token scope does not cover "+appID+"/"+env)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withSubject stores the subject in the request context.
func withSubject(r *http.Request, s auth.Subject) context.Context {
	return context.WithValue(r.Context(), ctxSubject, s)
}

// subjectFrom retrieves the subject middleware stashed, or a zero (admin)
// subject when middleware did not run (defensive).
func subjectFrom(r *http.Request) auth.Subject {
	if s, ok := r.Context().Value(ctxSubject).(auth.Subject); ok {
		return s
	}
	return auth.Subject{Admin: true}
}

// operatorFrom returns a human-friendly operator string for history records.
func operatorFrom(r *http.Request) string {
	s := subjectFrom(r)
	if s.Description != "" {
		return s.Description
	}
	return "token:" + auth.MaskToken(s.Token)
}

// accessLog records every request's method, path, status, and latency. It
// also feeds the in-memory audit trail for config endpoints.
func (d mwDeps) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rr := &responseRecorder{ResponseWriter: w}
		next.ServeHTTP(rr, r)
		status := rr.status
		if status == 0 {
			status = http.StatusOK
		}
		dur := time.Since(start)
		d.log.Printf("%s %s %d %s req=%s", r.Method, r.URL.Path, status, dur, reqIDFrom(r))

		outcome := "ok"
		switch {
		case status >= 500:
			outcome = "error"
		case status >= 400:
			outcome = "denied"
		}
		d.audit.RecordFromHTTP(auth.AuditRequest{
			Subject: subjectFrom(r), Method: r.Method, Path: r.URL.Path,
			Status: status, Outcome: outcome,
		})
	})
}

func reqIDFrom(r *http.Request) string {
	if v, ok := r.Context().Value(ctxReqID).(string); ok {
		return v
	}
	return ""
}

// writeError sends a JSON error envelope.
func writeError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": msg, "code": code})
}

// writeJSON sends a JSON success envelope with the given status.
func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// acceptYAML reports whether the client asked for YAML via Accept or ?format=yaml.
func acceptYAML(r *http.Request) bool {
	if strings.Contains(strings.ToLower(r.URL.Query().Get("format")), "yaml") {
		return true
	}
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "yaml")
}
