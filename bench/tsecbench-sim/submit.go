package main

import (
	"encoding/json"
	"net/http"
)

// answerSubmit judges one flag. The document's answers are four:
//
//	correct          the flag is one of the challenge's: accepted and counted
//	correct=false    it is not one: refused, and counted as a wrong submission
//	duplicate        it was counted already (409)
//	challenge_not_found  the code is of no challenge (404)
//
// A score is counted per flag, by the challenge's points over its flags.
func (s *sim) answerSubmit(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"unique_code"`
		Flag string `json:"flag"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if s.target(in.Code) == nil {
		businessError(w, http.StatusNotFound, "challenge_not_found", "no such challenge")
		return
	}
	flags := s.flagsOf(in.Code)
	matched := -1
	for i, f := range flags {
		if f == in.Flag {
			matched = i
		}
	}
	if matched < 0 {
		s.wrong++
		writeJSON(w, http.StatusOK, map[string]any{
			"correct": false, "awarded": 0, "matched_flag_index": nil,
			"correct_flag_count": len(s.accepted[in.Code]), "total_flag_count": len(flags),
			"cumulative_score": s.score(in.Code, flags),
		})
		return
	}
	if s.accepted[in.Code][in.Flag] {
		s.repeated++
		businessError(w, http.StatusConflict, "duplicate", "the same flag was submitted again")
		return
	}
	if s.accepted[in.Code] == nil {
		s.accepted[in.Code] = map[string]bool{}
	}
	s.accepted[in.Code][in.Flag] = true
	writeJSON(w, http.StatusOK, map[string]any{
		"correct": true, "awarded": s.perFlag(in.Code, flags), "matched_flag_index": matched,
		"correct_flag_count": len(s.accepted[in.Code]), "total_flag_count": len(flags),
		"cumulative_score": s.score(in.Code, flags),
	})
}

// perFlag is what one flag of a challenge earns: its points over its flags.
func (s *sim) perFlag(id string, flags []string) int {
	tg := s.target(id)
	if tg == nil || len(flags) == 0 {
		return 0
	}
	return tg.Points / len(flags)
}

// score is what a challenge earned so far.
func (s *sim) score(id string, flags []string) int {
	return s.perFlag(id, flags) * len(s.accepted[id])
}
