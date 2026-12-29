package main

import (
	"errors"
	"testing"
)

func TestWorkflowEvaluatorCannotReuseStaleSuccess(t *testing.T) {
	available := true
	task := CollabTask{ID: "sheet", NoFlags: true, EvaluateWFA: func(string, string) (EvalScore, error) {
		if !available {
			return EvalScore{}, errors.New("incomplete write")
		}
		return EvalScore{Resolved: true, ContinuousScore: 100}, nil
	}}
	r := newSingleTaskRange(task, "", "", nil, nil)
	if !r.FinalScore().Resolved {
		t.Fatal("initial assessment lost")
	}
	available = false
	if s := r.FinalScore(); s.Resolved || s.ContinuousScore != 0 || s.Summary == "" {
		t.Fatalf("stale result: %+v", s)
	}
}
