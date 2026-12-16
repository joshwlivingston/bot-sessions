package main

import (
	"testing"
)

func setPRs(t *testing.T, e *env, prs map[int][]int, err error) *[][]int {
	t.Helper()
	var calls [][]int
	e.fetchNumbers = func(_ *env, _, _ string, numbers []int) (map[int][]int, error) {
		calls = append(calls, numbers)
		return prs, err
	}
	return &calls
}
