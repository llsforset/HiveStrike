package main

import (
	"encoding/json"
	"net/http"
)

// The five endpoints of the TSecBench document, answered the way the
// adapter's tests expect them. What a call answers is decided by the state
// of the stand-in, not by a script: a start is answered by what is started,
// a submission by the flags the challenge has.

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// businessError is the platform's shape for an error: a code, a message and
// the field errors of a 422.
func businessError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"code": code, "message": message, "detail": map[string]any{}})
}

func (s *sim) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get("BENCHMARK_TOKEN") != s.token {
		businessError(w, http.StatusNotFound, "task_not_found", "invalid token")
		return
	}
	call := r.Method + " " + r.URL.Path
	switch call {
	case "GET " + challenges:
		s.answerList(w)
	case "POST " + challenges + "/start":
		s.answerStart(w, r.URL.Query().Get("unique_code"))
	case "POST " + challenges + "/close":
		s.answerClose(w, r.URL.Query().Get("unique_code"))
	case "GET " + challenges + "/hint":
		s.answerHint(w, r.URL.Query().Get("unique_code"))
	case "POST " + challenges + "/submit":
		s.answerSubmit(w, r)
	default:
		businessError(w, http.StatusNotFound, "not_found", "no such endpoint")
	}
}

// answerList is what the platform knows about every challenge: its flags and
// progress, and whether its target runs and where.
func (s *sim) answerList(w http.ResponseWriter) {
	out := make([]map[string]any, 0, 16)
	for _, tg := range s.tb.Challenges() {
		flags := s.flagsOf(tg.ID)
		status, addrs := "stopped", []string{}
		if s.started[tg.ID] {
			status, addrs = "available", addressesOf(tg)
		}
		out = append(out, map[string]any{
			"unique_code": tg.ID, "description": tg.Description, "difficulty": "easy", "level": 1,
			"total_score": tg.Points, "flag_count": len(flags), "correct_flag_count": len(s.accepted[tg.ID]),
			"is_completed": len(s.accepted[tg.ID]) >= len(flags), "container_status": status, "container_addr": addrs,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// answerStart starts a target and answers its addresses. A target that runs
// already answers them again. When the platform's every slot is taken the
// document answers invalid_state.
func (s *sim) answerStart(w http.ResponseWriter, id string) {
	tg := s.target(id)
	if tg == nil {
		businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
		return
	}
	if !s.started[id] && s.running() >= startMax {
		businessError(w, http.StatusConflict, "invalid_state", "active instance limit reached")
		return
	}
	s.started[id] = true
	writeJSON(w, http.StatusOK, map[string]any{"unique_code": id, "container_addr": addressesOf(*tg)})
}

// answerClose stops a target and frees its slot. It is idempotent.
func (s *sim) answerClose(w http.ResponseWriter, id string) {
	if s.target(id) == nil {
		businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
		return
	}
	s.started[id] = false
	writeJSON(w, http.StatusOK, map[string]any{"unique_code": id, "closed": true})
}

// answerHint answers the testbed's hint of a challenge. A completed challenge
// has no hint left, which the document answers invalid_state.
func (s *sim) answerHint(w http.ResponseWriter, id string) {
	tg := s.target(id)
	if tg == nil {
		businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
		return
	}
	if len(s.accepted[id]) >= len(s.flagsOf(id)) {
		businessError(w, http.StatusConflict, "invalid_state", "the challenge is completed")
		return
	}
	s.hinted[id] = true
	writeJSON(w, http.StatusOK, map[string]any{"unique_code": id, "hint": tg.Hint})
}
